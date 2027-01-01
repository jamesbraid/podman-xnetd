// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jamesbraid/podman-xnetd/internal/config"
	"github.com/jamesbraid/podman-xnetd/internal/proto"
	"go.podman.io/common/libnetwork/types"
	"golang.org/x/sys/unix"
)

type pluginTestBackend struct {
	gone        bool
	replaced    bool
	status      types.StatusBlock
	events      []string
	leases      map[string]string
	partial     bool
	teardownErr error
}

func (b *pluginTestBackend) HasLease(req types.NetworkOptions) (bool, error) {
	for name := range req.Networks {
		if b.leases[name] == req.ContainerID {
			return true, nil
		}
	}
	return false, nil
}

func (b *pluginTestBackend) NetworkInspect(name string) (types.Network, error) {
	if b.gone {
		return types.Network{}, types.ErrNoSuchNetwork
	}
	if b.replaced {
		return types.Network{Name: name, ID: "new", Driver: types.BridgeNetworkDriver}, nil
	}
	return types.Network{Name: name, ID: name + "-bridge", Driver: types.BridgeNetworkDriver}, nil
}

func (b *pluginTestBackend) Setup(path string, opts types.SetupOptions) (map[string]types.StatusBlock, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	for name, options := range opts.Networks {
		b.events = append(b.events, "setup "+name)
		if name == "bad" {
			if b.partial {
				b.leases[name] = opts.ContainerID
			}
			return nil, errors.New("injected setup failure")
		}
		if len(opts.Networks) != 1 || len(opts.ContainerID) != 64 || opts.ContainerName != "app" ||
			options.InterfaceName != pluginTestInterface(name) || !reflect.DeepEqual(options.Aliases, []string{"alias"}) ||
			len(options.StaticIPs) != 1 || !options.StaticIPs[0].Equal(net.ParseIP("192.0.2.10")) {
			return nil, fmt.Errorf("unexpected setup options: %+v", opts)
		}
		b.leases[name] = opts.ContainerID
		options.StaticIPs = []net.IP{net.ParseIP("192.0.2.10"), net.ParseIP("2001:db8::10")}
		opts.Networks[name] = options
		return map[string]types.StatusBlock{name: b.networkStatus(name)}, nil
	}
	return nil, errors.New("setup has no networks")
}

func (b *pluginTestBackend) Teardown(path string, opts types.TeardownOptions) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	for name, options := range opts.Networks {
		if len(opts.Networks) != 1 || b.leases[name] != opts.ContainerID || options.InterfaceName != pluginTestInterface(name) || len(options.StaticIPs) != 0 {
			return fmt.Errorf("unexpected teardown options: %+v", opts)
		}
		if b.teardownErr != nil {
			return b.teardownErr
		}
		delete(b.leases, name)
		b.events = append(b.events, "teardown "+name)
		return nil
	}
	return errors.New("teardown has no networks")
}

func pluginTestInterface(network string) string {
	switch network {
	case "b":
		return "eth8"
	case "bad":
		return "eth9"
	default:
		return "eth7"
	}
}

func (b *pluginTestBackend) networkStatus(name string) types.StatusBlock {
	status := b.status
	status.Interfaces = map[string]types.NetInterface{pluginTestInterface(name): b.status.Interfaces["eth7"]}
	return status
}

type testPluginNamespaces struct {
	ns         fileIdentity
	backend    *pluginTestBackend
	pins       map[fileIdentity]bool
	markerGone bool
}

func testFDIdentity(fd int) (fileIdentity, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return fileIdentity{}, err
	}
	return fileIdentity{Dev: uint64(stat.Dev), Ino: stat.Ino}, nil
}

func (n *testPluginNamespaces) identify(fd, uid int) (fileIdentity, error) {
	got, err := testFDIdentity(fd)
	if err != nil {
		return fileIdentity{}, err
	}
	if got != n.ns && !n.pins[got] {
		return fileIdentity{}, errors.New("unexpected namespace descriptor")
	}
	return n.ns, nil
}

func (n *testPluginNamespaces) marker(uid int, name string) (fileIdentity, error) {
	if n.markerGone {
		return fileIdentity{}, os.ErrNotExist
	}
	return fileIdentity{Dev: 1, Ino: 2}, nil
}

func (n *testPluginNamespaces) pin(path string, fd int) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	key, err := testFDIdentity(int(f.Fd()))
	if err == nil {
		n.pins[key] = true
	}
	return errors.Join(err, f.Close())
}

func (n *testPluginNamespaces) unpin(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (n *testPluginNamespaces) hasInterface(fd int, name string) (bool, error) {
	for network := range n.backend.leases {
		if pluginTestInterface(network) == name {
			return true, nil
		}
	}
	return false, nil
}

func TestPluginLifecycle(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the broker accepts rootless peers")
	}
	subnet4, _ := types.ParseCIDR("192.0.2.10/24")
	subnet6, _ := types.ParseCIDR("2001:db8::10/64")
	backend := &pluginTestBackend{leases: map[string]string{}, status: types.StatusBlock{
		Interfaces: map[string]types.NetInterface{"eth7": {MacAddress: types.HardwareAddr{2, 0, 0, 0, 0, 7}, Subnets: []types.NetAddress{
			{IPNet: subnet4, Gateway: net.ParseIP("192.0.2.1")},
			{IPNet: subnet6, Gateway: net.ParseIP("2001:db8::1")},
		}}},
		DNSServerIPs:     []net.IP{net.ParseIP("192.0.2.1"), net.ParseIP("2001:db8::1")},
		DNSSearchDomains: []string{"dns.podman"},
	}}
	ns, err := os.Open("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close()
	expected, err := testFDIdentity(int(ns.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	nsPath := filepath.Join(state, "netns-fixture")
	if err := os.Symlink("/proc/self/ns/net", nsPath); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	socket, err := filepath.Rel(wd, filepath.Join(state, "broker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	uid := os.Getuid()
	srv := &server{
		allowed: config.Policy{uid: {"a": true, "b": true, "bad": true}},
		plugin: &pluginBroker{
			backend: backend, stateDir: state, locks: newCidLocks(),
			namespaces: &testPluginNamespaces{ns: expected, backend: backend, pins: map[fileIdentity]bool{}},
			announce:   func(string, map[string]types.StatusBlock) {},
		},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			srv.handleConn(conn)
		}
	}()
	defer func() {
		listener.Close()
		<-done
	}()

	call := func(action, bridge, wantError string) {
		t.Helper()
		plugin := proto.PluginNetwork{Marker: filepath.Base(nsPath), Network: bridge, Options: types.PerNetworkOptions{
			InterfaceName: pluginTestInterface(bridge), Aliases: []string{"alias"}, StaticIPs: []net.IP{net.ParseIP("192.0.2.10")},
		}}
		req := proto.Request{Action: "plugin-" + action, ContainerID: strings.Repeat("ab", 32), ContainerName: "app", Plugin: &plugin}
		var response proto.Response
		if binary := os.Getenv("XNETD_TEST_PLUGIN"); binary != "" {
			input, err := json.Marshal(map[string]any{
				"container_id": req.ContainerID, "container_name": req.ContainerName,
				"network":         types.Network{Options: map[string]string{"rootful_network": bridge}},
				"network_options": plugin.Options,
			})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, action, nsPath)
			cmd.Env = append(os.Environ(), "XNETD_PLUGIN_SOCKET="+socket)
			cmd.Stdin = bytes.NewReader(input)
			output, runErr := cmd.Output()
			response.OK = runErr == nil
			switch {
			case runErr != nil:
				err = json.Unmarshal(output, &response)
			case action == "setup":
				err = json.Unmarshal(output, &response.Status)
			case len(output) != 0:
				err = fmt.Errorf("unexpected teardown output: %s", output)
			}
			if err != nil {
				t.Fatalf("plugin %s %s: %v, exit %v, stdout %q", action, bridge, err, runErr, output)
			}
		} else {
			var err error
			response, err = proto.RoundTrip(socket, req, int(ns.Fd()))
			if err != nil {
				t.Fatal(err)
			}
		}
		if response.OK != (wantError == "") || response.Error != wantError {
			t.Fatalf("%s %s: got %+v, want error %q", action, bridge, response, wantError)
		}
		if response.OK && action == "setup" {
			want := backend.networkStatus(bridge)
			if !reflect.DeepEqual(response.Status, &want) {
				t.Fatalf("%s %s: got status %+v, want %+v", action, bridge, response.Status, want)
			}
		}
	}

	call("setup", "unlisted", "network not allowed")
	call("setup", "a", "")
	call("setup", "a", "")
	call("setup", "bad", "injected setup failure")
	call("teardown", "a", "")
	call("setup", "a", "")
	call("setup", "b", "")
	srv.setAllowed(config.Policy{uid: {"b": true}})
	call("setup", "a", "network not allowed")
	call("teardown", "a", "")
	call("teardown", "a", "")
	srv.setAllowed(config.Policy{})
	call("teardown", "a", "uid not allowed")
	call("setup", "b", "uid not allowed")
	call("teardown", "b", "")
	if srv.plugin.owns(uid, "") {
		t.Fatal("retained cleanup access after last teardown")
	}

	listener.Close()
	<-done
	want := []string{"setup a", "setup bad", "teardown a", "setup a", "setup b", "teardown a", "teardown b"}
	if !reflect.DeepEqual(backend.events, want) || len(backend.leases) != 0 {
		t.Fatalf("backend events %v, leases %v", backend.events, backend.leases)
	}
}

func TestPluginRecovery(t *testing.T) {
	dir := t.TempDir()
	uid := os.Getuid()
	if err := os.Mkdir(filepath.Join(dir, "netns"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "netns", "netns-recovery"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPluginMarker(dir, uid, "netns-recovery"); err != nil {
		t.Fatal(err)
	}
	if _, err := readPluginMarker(dir, uid+1, "netns-recovery"); err == nil {
		t.Fatal("accepted another user's mountpoint")
	}

	ns, err := os.Open("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close()
	fd := int(ns.Fd())
	identity, err := testFDIdentity(fd)
	if err != nil {
		t.Fatal(err)
	}
	backend := &pluginTestBackend{
		leases: map[string]string{}, partial: true, teardownErr: errors.New("injected teardown failure"),
	}
	namespaces := &testPluginNamespaces{ns: identity, backend: backend, pins: map[fileIdentity]bool{}}
	broker := &pluginBroker{
		backend: backend, stateDir: dir, locks: newCidLocks(), namespaces: namespaces,
		announce: func(string, map[string]types.StatusBlock) {},
	}
	srv := &server{plugin: broker, allowed: config.Policy{101: {"bad": true}, 102: {"bad": true}}}
	req := proto.Request{
		Action: "plugin-setup", ContainerID: strings.Repeat("cd", 32), ContainerName: "app",
		Plugin: &proto.PluginNetwork{Marker: "netns-recovery", Network: "bad", Options: types.PerNetworkOptions{
			InterfaceName: pluginTestInterface("bad"),
		}},
	}
	if out := srv.handleRequest(101, req, fd); out.OK ||
		!strings.Contains(out.Error, "injected setup failure") || !strings.Contains(out.Error, "injected teardown failure") {
		t.Fatalf("partial failure: %+v", out)
	}
	id := pluginID(101, identity, req.ContainerID, "bad")
	path := filepath.Join(dir, "plugin", id+".json")
	record, err := readPluginAttachment(path, id)
	if err != nil || record == nil || record.Phase != phaseDetaching {
		t.Fatalf("record=%+v err=%v", record, err)
	}

	req.Action = "plugin-teardown"
	if out := srv.handleRequest(102, req, fd); !out.OK || backend.leases["bad"] != id {
		t.Fatalf("another account touched the lease: %+v", out)
	}
	backend.teardownErr = nil
	if err := broker.recover(); err != nil || len(backend.leases) != 0 {
		t.Fatalf("failed teardown still pending with live marker: %v", err)
	}
	for _, phase := range []pluginPhase{phaseSettingUp, phaseAttached} {
		if err := namespaces.pin(path+".ns", fd); err != nil {
			t.Fatal(err)
		}
		backend.leases["bad"] = id
		record.Phase = phase
		if phase == phaseAttached {
			record.Status = &types.StatusBlock{}
		}
		if err := writePluginAttachment(path, *record); err != nil {
			t.Fatal(err)
		}
		if phase == phaseSettingUp {
			if err := broker.recover(); err != nil || len(backend.leases) != 0 {
				t.Fatalf("interrupted setup still pending: %v", err)
			}
		}
	}
	if err := broker.recover(); err != nil || backend.leases["bad"] != id {
		t.Fatalf("recovery touched a live marker: %v", err)
	}
	namespaces.markerGone = true
	if err := broker.recover(); err != nil || len(backend.leases) != 0 {
		t.Fatalf("recovery retained missed teardown: %v", err)
	}
	for _, gone := range []bool{true, false} {
		backend.gone, backend.replaced = gone, !gone
		if err := namespaces.pin(path+".ns", fd); err != nil {
			t.Fatal(err)
		}
		if err := writePluginAttachment(path, *record); err != nil {
			t.Fatal(err)
		}
		if err := broker.recover(); err != nil {
			t.Fatalf("removed bridge: %v", err)
		}
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 0 {
		t.Fatalf("recovery retained state: %v, %v", entries, err)
	}
	if len(broker.locks.m) != 0 {
		t.Fatal("idle plugin lock retained")
	}
}
