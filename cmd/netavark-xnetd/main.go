// SPDX-License-Identifier: Apache-2.0
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jamesbraid/podman-xnetd/internal/proto"
	"go.podman.io/common/libnetwork/types"
	"golang.org/x/sys/unix"
)

var version = "dev"

type invocation struct {
	ContainerID   string                  `json:"container_id"`
	ContainerName string                  `json:"container_name"`
	PortMappings  []types.PortMapping     `json:"port_mappings"`
	Network       types.Network           `json:"network"`
	Options       types.PerNetworkOptions `json:"network_options"`
}

func main() {
	socket := os.Getenv("XNETD_PLUGIN_SOCKET")
	if socket == "" {
		socket = "/var/lib/xnetd/sock"
	}
	out := json.NewEncoder(os.Stdout)
	if err := run(os.Args[1:], os.Stdin, out, socket); err != nil {
		_ = out.Encode(map[string]string{"error": err.Error()})
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out *json.Encoder, socket string) error {
	if len(args) == 1 {
		switch args[0] {
		case "info":
			return out.Encode(map[string]string{"version": version, "api_version": "1.0.0"})
		case "create":
			var network types.Network
			if err := json.NewDecoder(in).Decode(&network); err != nil {
				return err
			}
			if err := validateNetwork(network); err != nil {
				return err
			}
			// An empty local subnet list gives the host allocator sole ownership.
			delete(network.IPAMOptions, types.Driver)
			return out.Encode(network)
		}
	}
	if len(args) != 2 || (args[0] != "setup" && args[0] != "teardown") {
		return errors.New("expected info, create, setup <netns> or teardown <netns>")
	}
	var op invocation
	if err := json.NewDecoder(in).Decode(&op); err != nil {
		return err
	}
	if err := validateNetwork(op.Network); err != nil {
		return err
	}
	if args[0] == "setup" && len(op.PortMappings) != 0 {
		return errors.New("xnetd plugin does not support published ports")
	}
	fd, err := unix.Open(args[1], unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open network namespace: %w", err)
	}
	defer unix.Close(fd)

	resp, err := proto.RoundTrip(socket, proto.Request{
		Action:        "plugin-" + args[0],
		ContainerID:   op.ContainerID,
		ContainerName: op.ContainerName,
		Plugin: &proto.PluginNetwork{
			Marker:  filepath.Base(args[1]),
			Network: op.Network.Options["rootful_network"],
			Options: op.Options,
		},
	}, fd)
	if err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	if args[0] == "setup" {
		if resp.Status == nil {
			return errors.New("xnetd returned no setup status")
		}
		return out.Encode(resp.Status)
	}
	return nil
}

func validateNetwork(network types.Network) error {
	if len(network.Options) != 1 || network.Options["rootful_network"] == "" {
		return errors.New("set exactly one network option, rootful_network=<name>")
	}
	if len(network.Subnets) != 0 || len(network.Routes) != 0 || len(network.NetworkDNSServers) != 0 ||
		network.IPv6Enabled || network.Internal || network.NetworkInterface != "" {
		return errors.New("subnets, routes, DNS servers and bridge settings come from the rootful network")
	}
	if driver := network.IPAMOptions[types.Driver]; driver != "" && driver != types.HostLocalIPAMDriver {
		return fmt.Errorf("unsupported local IPAM driver %q", driver)
	}
	return nil
}
