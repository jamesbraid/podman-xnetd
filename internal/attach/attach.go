// SPDX-License-Identifier: Apache-2.0

// Package attach wires container netns to podman networks via libnetwork.
package attach

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strings"

	"go.podman.io/common/libnetwork/netavark"
	"go.podman.io/common/libnetwork/types"
	pconfig "go.podman.io/common/pkg/config"

	"github.com/jamesbraid/podman-xnetd/internal/config"
	"github.com/jamesbraid/podman-xnetd/internal/proto"
)

// Attacher wires container network namespaces to rootful networks via the
// netavark backend. cfg is xnetd's own config (StateDir + binary paths).
type Attacher struct {
	iface types.ContainerNetwork
	cfg   *config.Config
}

// New builds a netavark-backed Attacher. It constructs podman's own config
// (config.Default) for the library and sources dirs/binaries from cfg.
func New(cfg *config.Config) (*Attacher, error) {
	if cfg == nil {
		return nil, errors.New("attach: nil config")
	}
	pcfg, err := pconfig.Default()
	if err != nil {
		return nil, err
	}
	iface, err := netavark.NewNetworkInterface(&netavark.InitConfig{
		Config:           pcfg,
		NetworkConfigDir: cfg.Libnetwork.NetworkConfigDir,
		NetworkRunDir:    cfg.Libnetwork.NetworkRunDir,
		NetavarkBinary:   cfg.Paths.Netavark,
		AardvarkBinary:   cfg.Paths.Aardvark,
	})
	if err != nil {
		return nil, err
	}
	return &Attacher{iface: iface, cfg: cfg}, nil
}

func (a *Attacher) NetworkInspect(name string) (types.Network, error) {
	return a.iface.NetworkInspect(name)
}

func (a *Attacher) Setup(namespacePath string, options types.SetupOptions) (map[string]types.StatusBlock, error) {
	return a.iface.Setup(namespacePath, options)
}

func (a *Attacher) Teardown(namespacePath string, options types.TeardownOptions) error {
	err := a.iface.Teardown(namespacePath, options)
	if err != nil && strings.HasPrefix(err.Error(), "IPAM error:") {
		held, checkErr := a.HasLease(proto.Request{ContainerID: options.ContainerID, Networks: slices.Collect(maps.Keys(options.Networks))})
		if checkErr != nil {
			return errors.Join(err, checkErr)
		}
		if !held {
			return nil
		}
	}
	return err
}

func (a *Attacher) netnsPath(cid string) string {
	return filepath.Join(a.cfg.Runtime.StateDir, "netns", cid)
}

func ifaceName(i int) string { return fmt.Sprintf("eth%d", i) }

func parseStaticIPs(ss []string) ([]net.IP, error) {
	if len(ss) == 0 {
		return nil, nil
	}
	out := make([]net.IP, 0, len(ss))
	for _, s := range ss {
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, fmt.Errorf("attach: invalid static IP %q", s)
		}
		out = append(out, ip)
	}
	return out, nil
}

func (a *Attacher) buildNetworkOptions(req proto.Request) (types.NetworkOptions, error) {
	nets := make(map[string]types.PerNetworkOptions, len(req.Networks))
	for i, name := range req.Networks {
		ips, err := parseStaticIPs(req.StaticIPs[name])
		if err != nil {
			return types.NetworkOptions{}, err
		}
		nets[name] = types.PerNetworkOptions{InterfaceName: ifaceName(i), StaticIPs: ips}
	}
	return types.NetworkOptions{ContainerID: req.ContainerID, ContainerName: req.ContainerName, Networks: nets}, nil
}

func validate(req proto.Request) error {
	if req.ContainerID == "" {
		return errors.New("attach: empty ContainerID")
	}
	return nil
}

func (a *Attacher) Attach(req proto.Request) (map[string]types.StatusBlock, error) {
	if err := validate(req); err != nil {
		return nil, err
	}
	if len(req.Networks) == 0 {
		return nil, errors.New("attach: no networks requested")
	}
	opts, err := a.buildNetworkOptions(req)
	if err != nil {
		return nil, err
	}
	return a.Setup(a.netnsPath(req.ContainerID), types.SetupOptions{NetworkOptions: opts})
}

func (a *Attacher) Detach(req proto.Request) error {
	if err := validate(req); err != nil {
		return err
	}
	opts, err := a.buildNetworkOptions(req)
	if err != nil {
		return err
	}
	return a.Teardown(a.netnsPath(req.ContainerID), types.TeardownOptions{NetworkOptions: opts})
}
