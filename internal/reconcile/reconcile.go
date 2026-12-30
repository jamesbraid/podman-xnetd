// SPDX-License-Identifier: Apache-2.0

// Package reconcile reaps attachments left by containers that exited while
// the daemon was down.
package reconcile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jamesbraid/podman-xnetd/internal/proto"
	"golang.org/x/sys/unix"
)

type Phase string

const (
	Pinning   Phase = "pinning"
	SettingUp Phase = "setting-up"
	Attached  Phase = "attached"
	Detaching Phase = "detaching"
	Detached  Phase = "detached"
)

// AttachCfg gives recovery the original interface order and container lifetime.
type AttachCfg struct {
	OwnerUID   *int                `json:"owner_uid,omitempty"`
	ResolvConf string              `json:"resolv_conf,omitempty"`
	Networks   []string            `json:"networks"`
	StaticIPs  map[string][]string `json:"static_ips,omitempty"`
	Name       string              `json:"name,omitempty"`
	Process    *Process            `json:"process,omitempty"`
	Phase      Phase               `json:"phase,omitempty"`
}

type backend interface {
	Detach(proto.Request) error
	UnpinNetns(string) error
}

func cfgPath(stateDir, cid string) string {
	return filepath.Join(stateDir, "cfg", cid+".json")
}

func WriteAttachCfg(stateDir, cid string, cfg AttachCfg) error {
	path := cfgPath(stateDir, cid)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path+".pending", os.O_CREATE|os.O_TRUNC|os.O_WRONLY|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := json.NewEncoder(file).Encode(cfg); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func RemoveAttachCfg(stateDir, cid string) error {
	err := os.Remove(cfgPath(stateDir, cid))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func ReadAttachCfg(stateDir, cid string) (AttachCfg, bool, error) {
	data, err := os.ReadFile(cfgPath(stateDir, cid))
	if errors.Is(err, os.ErrNotExist) {
		return AttachCfg{}, false, nil
	}
	if err != nil {
		return AttachCfg{}, false, err
	}
	var cfg AttachCfg
	if err := json.Unmarshal(data, &cfg); err != nil {
		return AttachCfg{}, false, err
	}
	return cfg, true, nil
}

func pinMounted(stateDir, cid string) (bool, error) {
	dir := filepath.Join(stateDir, "netns")
	var pin, parent unix.Stat_t
	err := unix.Stat(filepath.Join(dir, cid), &pin)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := unix.Stat(dir, &parent); err != nil {
		return false, err
	}
	return pin.Dev != parent.Dev, nil
}

// RecoverAttachment reports whether the container ID is free for a new attach.
func RecoverAttachment(a backend, stateDir, cid string) (bool, error) {
	return recoverAttachment(a, stateDir, cid, false)
}

func Poststop(a backend, stateDir, cid string) error {
	_, err := recoverAttachment(a, stateDir, cid, true)
	return err
}

func recoverAttachment(a backend, stateDir, cid string, poststop bool) (bool, error) {
	cfg, found, err := ReadAttachCfg(stateDir, cid)
	if err != nil {
		return false, err
	}
	switch cfg.Phase {
	case "":
		if !poststop {
			mounted, err := pinMounted(stateDir, cid)
			if err != nil || mounted {
				return false, err
			}
		}
	case Attached:
		if cfg.Process == nil {
			return false, errors.New("attached record has no process identity")
		}
		alive, err := cfg.Process.alive()
		if alive || err != nil {
			return false, err
		}
	case Pinning, SettingUp, Detaching, Detached:
	default:
		return false, fmt.Errorf("unknown attach phase %q", cfg.Phase)
	}
	err = cleanup(a, stateDir, cid, cfg, found)
	return err == nil, err
}

// Cleanup rolls back an attach that could not finish.
func Cleanup(a backend, stateDir, cid string) error {
	cfg, found, err := ReadAttachCfg(stateDir, cid)
	if err != nil {
		return err
	}
	return cleanup(a, stateDir, cid, cfg, found)
}

func cleanup(a backend, stateDir, cid string, cfg AttachCfg, found bool) error {
	switch {
	case !found:
		mounted, err := pinMounted(stateDir, cid)
		if err != nil {
			return err
		}
		if mounted {
			return errors.New("pinned namespace has no attach record")
		}
	case cfg.Phase == Pinning || cfg.Phase == Detached:
	case cfg.Phase == "" || cfg.Phase == SettingUp || cfg.Phase == Attached || cfg.Phase == Detaching:
		if len(cfg.Networks) == 0 {
			return errors.New("attach record has no networks")
		}
		if cfg.Phase != Detaching {
			cfg.Phase = Detaching
			if err := WriteAttachCfg(stateDir, cid, cfg); err != nil {
				return err
			}
		}
		// Libnetwork supplies the lease it owns. A requested IP may have been reused.
		req := proto.Request{Action: "detach", ContainerID: cid, ContainerName: cfg.Name, Networks: cfg.Networks}
		if err := a.Detach(req); err != nil {
			return fmt.Errorf("detach: %w", err)
		}
		cfg.Phase = Detached
		if err := WriteAttachCfg(stateDir, cid, cfg); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown attach phase %q", cfg.Phase)
	}
	if err := a.UnpinNetns(cid); err != nil {
		return fmt.Errorf("unpin: %w", err)
	}
	return RemoveAttachCfg(stateDir, cid)
}

// Reconcile recovers incomplete setup and cleanup and reaps exited containers.
func Reconcile(a backend, stateDir string) error {
	containers := make(map[string]struct{})
	for _, dir := range []string{"cfg", "netns"} {
		entries, err := os.ReadDir(filepath.Join(stateDir, dir))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if dir == "cfg" {
				if cid, ok := strings.CutSuffix(entry.Name(), ".json.pending"); ok && proto.ValidContainerID(cid) && entry.Type().IsRegular() {
					if err := os.Remove(filepath.Join(stateDir, dir, entry.Name())); err != nil {
						return err
					}
					continue
				}
				if !strings.HasSuffix(entry.Name(), ".json") {
					continue
				}
				containers[strings.TrimSuffix(entry.Name(), ".json")] = struct{}{}
			} else {
				containers[entry.Name()] = struct{}{}
			}
		}
	}
	var errs []error
	for cid := range containers {
		if !proto.ValidContainerID(cid) {
			errs = append(errs, fmt.Errorf("invalid container ID %q in state directory", cid))
			continue
		}
		if _, err := RecoverAttachment(a, stateDir, cid); err != nil {
			errs = append(errs, fmt.Errorf("recover %s: %w", cid, err))
		}
	}
	return errors.Join(errs...)
}
