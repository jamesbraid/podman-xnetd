// SPDX-License-Identifier: Apache-2.0
package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sync"

	"github.com/jamesbraid/podman-xnetd/internal/auth"
	"github.com/jamesbraid/podman-xnetd/internal/config"
	"github.com/jamesbraid/podman-xnetd/internal/proto"
	"go.podman.io/common/libnetwork/types"
	"golang.org/x/sys/unix"
)

type pluginPhase string

const (
	phasePinning   pluginPhase = "pinning"
	phaseSettingUp pluginPhase = "setting-up"
	phaseAttached  pluginPhase = "attached"
	phaseDetaching pluginPhase = "detaching"
	phaseDetached  pluginPhase = "detached"
)

type pluginBackend interface {
	HasLease(types.NetworkOptions) (bool, error)
	NetworkInspect(string) (types.Network, error)
	Setup(string, types.SetupOptions) (map[string]types.StatusBlock, error)
	Teardown(string, types.TeardownOptions) error
}

type pluginBroker struct {
	ownerMu    sync.Mutex
	owned      map[int]map[string]bool
	backend    pluginBackend
	stateDir   string
	locks      *cidLocks
	namespaces pluginNamespaces
	announce   func(string, map[string]types.StatusBlock)
}

type pluginAttachment struct {
	OwnerUID    int                  `json:"owner_uid"`
	ContainerID string               `json:"container_id"`
	Namespace   fileIdentity         `json:"namespace"`
	MarkerName  string               `json:"marker_name"`
	Marker      fileIdentity         `json:"marker"`
	NetworkID   string               `json:"network_id"`
	Phase       pluginPhase          `json:"phase"`
	Options     types.NetworkOptions `json:"options"`
	Status      *types.StatusBlock   `json:"status,omitempty"`
}

func pluginID(uid int, ns fileIdentity, cid, network string) string {
	// IPAM and DNS share the host's container ID space.
	key := fmt.Sprintf("%d:%d:%d:%q:%q", uid, ns.Dev, ns.Ino, cid, network)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

func validPluginInterface(name string) bool {
	return name != "" && name != "lo" && len(name) < unix.IFNAMSIZ && auth.ValidName(name)
}

func (b *pluginBroker) handle(policy func() config.Policy, uid int, req proto.Request, fd int) proto.Response {
	if req.Plugin == nil || req.Plugin.Network == "" || !validMarker(req.Plugin.Marker) ||
		!validPluginInterface(req.Plugin.Options.InterfaceName) || len(req.Plugin.Options.Options) != 0 {
		return proto.Response{Error: "invalid plugin network options"}
	}
	ns, err := b.namespaces.identify(fd, uid)
	if err != nil {
		return proto.Response{Error: err.Error()}
	}
	netname := req.Plugin.Network
	id := pluginID(uid, ns, req.ContainerID, netname)
	defer b.locks.acquire(id)()
	allowed := policy()
	if uid == 0 || (!auth.Allowed(uid, allowed) && (req.Action != "plugin-teardown" || !b.owns(uid, id))) {
		return proto.Response{Error: "uid not allowed"}
	}
	setup := req.Action == "plugin-setup"
	if setup && !allowed.Permits(uid, []string{netname}) {
		return proto.Response{Error: "network not allowed"}
	}
	response, err := b.apply(uid, req, fd, ns, id, setup)
	if err != nil {
		return proto.Response{Error: err.Error()}
	}
	return response
}

func (b *pluginBroker) apply(uid int, req proto.Request, fd int, ns fileIdentity, id string, setup bool) (proto.Response, error) {
	netname := req.Plugin.Network
	opts := types.NetworkOptions{
		ContainerID:   id,
		ContainerName: req.ContainerName,
		Networks:      map[string]types.PerNetworkOptions{netname: req.Plugin.Options},
	}
	path := filepath.Join(b.stateDir, "plugin", id+".json")
	record, err := readPluginAttachment(path, id)
	if err != nil {
		return proto.Response{}, err
	}
	if record != nil {
		if record.OwnerUID != uid || record.ContainerID != req.ContainerID || record.Namespace != ns ||
			record.MarkerName != req.Plugin.Marker {
			return proto.Response{}, errors.New("plugin attachment owner or namespace mismatch")
		}
		if !setup {
			defer b.lockInterface(ns, record.Options.Networks[netname].InterfaceName)()
			return proto.Response{OK: true}, b.cleanup(path, netname, *record)
		}
		switch record.Phase {
		case phaseAttached:
			marker, err := b.namespaces.marker(uid, record.MarkerName)
			if err != nil {
				return proto.Response{}, err
			}
			if marker != record.Marker || !reflect.DeepEqual(record.Options, opts) {
				return proto.Response{}, errors.New("network is already attached with different options or mountpoint")
			}
			if err := b.checkBridge(netname, record.NetworkID); err != nil {
				return proto.Response{}, err
			}
			return proto.Response{OK: true, Status: record.Status}, nil
		case phasePinning, phaseDetached:
			if err := b.cleanup(path, netname, *record); err != nil {
				return proto.Response{}, err
			}
		default:
			return proto.Response{}, errors.New("incomplete plugin attachment awaiting teardown")
		}
	}
	if !setup {
		return proto.Response{OK: true}, nil
	}

	// Different bridges can target the same interface in one namespace.
	iface := req.Plugin.Options.InterfaceName
	defer b.lockInterface(ns, iface)()
	return b.setup(path, netname, fd, pluginAttachment{
		OwnerUID: uid, ContainerID: req.ContainerID, Namespace: ns,
		MarkerName: req.Plugin.Marker, Options: opts, Phase: phasePinning,
	})
}

func (b *pluginBroker) lockInterface(ns fileIdentity, name string) func() {
	return b.locks.acquire(fmt.Sprintf("iface:%d:%d:%s", ns.Dev, ns.Ino, name))
}

func (b *pluginBroker) setup(path, network string, fd int, record pluginAttachment) (proto.Response, error) {
	bridge, err := b.backend.NetworkInspect(network)
	if err != nil {
		return proto.Response{}, err
	}
	if bridge.Name != network || bridge.Driver != types.BridgeNetworkDriver || bridge.ID == "" {
		return proto.Response{}, fmt.Errorf("%q is not a rootful bridge name", network)
	}
	record.NetworkID = bridge.ID
	record.Marker, err = b.namespaces.marker(record.OwnerUID, record.MarkerName)
	if err != nil {
		return proto.Response{}, err
	}
	iface := record.Options.Networks[network].InterfaceName
	if exists, err := b.namespaces.hasInterface(fd, iface); err != nil {
		return proto.Response{}, err
	} else if exists {
		return proto.Response{}, fmt.Errorf("interface %q already exists", iface)
	}
	pin := path + ".ns"
	if _, err := os.Lstat(pin); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return proto.Response{}, err
		}
		return proto.Response{}, errors.New("orphaned plugin namespace pin")
	}
	if err := writePluginAttachment(path, record); err != nil {
		return proto.Response{}, err
	}
	b.track(record)
	if err := b.namespaces.pin(pin, fd); err != nil {
		return proto.Response{}, errors.Join(err, b.cleanup(path, network, record))
	}
	record.Phase = phaseSettingUp
	if err := writePluginAttachment(path, record); err != nil {
		record.Phase = phasePinning
		return proto.Response{}, errors.Join(err, b.cleanup(path, network, record))
	}
	opts := record.Options
	// Libnetwork replaces requested addresses with its assigned addresses.
	opts.Networks = maps.Clone(opts.Networks)
	status, err := b.backend.Setup(pin, types.SetupOptions{NetworkOptions: opts})
	if err != nil {
		exists, checkErr := b.namespaces.hasInterface(fd, iface)
		if checkErr != nil {
			return proto.Response{}, errors.Join(err, checkErr)
		}
		if !exists {
			held, checkErr := b.backend.HasLease(opts)
			if checkErr != nil {
				return proto.Response{}, errors.Join(err, checkErr)
			}
			if held {
				return proto.Response{}, errors.Join(err, b.cleanup(path, network, record))
			}
			if finishErr := b.finish(path, record); finishErr != nil {
				return proto.Response{}, errors.Join(err, finishErr)
			}
			return proto.Response{}, err
		}
		return proto.Response{}, errors.Join(err, b.cleanup(path, network, record))
	}
	result := status[network]
	if _, ok := result.Interfaces[iface]; !ok {
		err := errors.New("rootful setup returned no status for the requested interface")
		return proto.Response{}, errors.Join(err, b.cleanup(path, network, record))
	}
	record.Phase, record.Status = phaseAttached, &result
	if err := writePluginAttachment(path, record); err != nil {
		return proto.Response{}, errors.Join(err, b.cleanup(path, network, record))
	}
	b.announce(pin, status)
	return proto.Response{OK: true, Status: &result}, nil
}

var errBridgeChanged = errors.New("rootful bridge changed")

func (b *pluginBroker) checkBridge(name, id string) error {
	bridge, err := b.backend.NetworkInspect(name)
	if err != nil {
		return err
	}
	if bridge.Name != name || bridge.Driver != types.BridgeNetworkDriver || bridge.ID != id {
		return fmt.Errorf("%w: %q", errBridgeChanged, name)
	}
	return nil
}

func (b *pluginBroker) cleanup(path, network string, record pluginAttachment) error {
	switch record.Phase {
	case phasePinning, phaseDetached:
		return b.remove(path, record)
	case phaseSettingUp, phaseAttached, phaseDetaching:
	default:
		return fmt.Errorf("unknown plugin attachment phase %q", record.Phase)
	}
	if err := b.checkBridge(network, record.NetworkID); err != nil {
		if errors.Is(err, types.ErrNoSuchNetwork) || errors.Is(err, errBridgeChanged) {
			held, checkErr := b.backend.HasLease(record.Options)
			if held || checkErr != nil {
				return errors.Join(err, checkErr)
			}
			return b.finish(path, record)
		}
		return err
	}
	pin := path + ".ns"
	fd, err := unix.Open(pin, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	ns, err := b.namespaces.identify(fd, record.OwnerUID)
	if err != nil {
		return err
	}
	if ns != record.Namespace {
		return errors.New("pinned namespace does not match plugin attachment")
	}
	record.Phase = phaseDetaching
	if err := writePluginAttachment(path, record); err != nil {
		return err
	}
	opts := record.Options
	opts.Networks = maps.Clone(opts.Networks)
	networkOpts := opts.Networks[network]
	// Libnetwork loads the actual lease by ID. Requested addresses may be in use again.
	networkOpts.StaticIPs = nil
	opts.Networks[network] = networkOpts
	if err := b.backend.Teardown(pin, types.TeardownOptions{NetworkOptions: opts}); err != nil {
		return err
	}
	return b.finish(path, record)
}

func (b *pluginBroker) finish(path string, record pluginAttachment) error {
	record.Phase = phaseDetached
	if err := writePluginAttachment(path, record); err != nil {
		return err
	}
	return b.remove(path, record)
}

func (b *pluginBroker) remove(path string, record pluginAttachment) error {
	if err := b.namespaces.unpin(path + ".ns"); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b.ownerMu.Lock()
	defer b.ownerMu.Unlock()
	delete(b.owned[record.OwnerUID], record.Options.ContainerID)
	if len(b.owned[record.OwnerUID]) == 0 {
		delete(b.owned, record.OwnerUID)
	}
	return nil
}

func readPluginAttachment(path, id string) (*pluginAttachment, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var record pluginAttachment
	if err := json.NewDecoder(f).Decode(&record); err != nil {
		return nil, err
	}
	if record.OwnerUID <= 0 || !auth.ValidID(record.ContainerID) || !validMarker(record.MarkerName) ||
		record.Options.ContainerID != id || record.NetworkID == "" || len(record.Options.Networks) != 1 ||
		(record.Phase == phaseAttached && record.Status == nil) {
		return nil, errors.New("invalid plugin attachment record")
	}
	for network, opts := range record.Options.Networks {
		if !validPluginInterface(opts.InterfaceName) || pluginID(record.OwnerUID, record.Namespace, record.ContainerID, network) != id {
			return nil, errors.New("plugin attachment identity mismatch")
		}
	}
	return &record, nil
}

func writePluginAttachment(path string, record pluginAttachment) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path+".pending", os.O_CREATE|os.O_TRUNC|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(json.NewEncoder(f).Encode(record), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Keep the socket open to former grantees only while they own attachments.
func (b *pluginBroker) track(record pluginAttachment) {
	b.ownerMu.Lock()
	defer b.ownerMu.Unlock()
	if b.owned == nil {
		b.owned = make(map[int]map[string]bool)
	}
	if b.owned[record.OwnerUID] == nil {
		b.owned[record.OwnerUID] = make(map[string]bool)
	}
	b.owned[record.OwnerUID][record.Options.ContainerID] = true
}

func (b *pluginBroker) owns(uid int, id string) bool {
	b.ownerMu.Lock()
	defer b.ownerMu.Unlock()
	if id == "" {
		return len(b.owned[uid]) != 0
	}
	return b.owned[uid][id]
}
