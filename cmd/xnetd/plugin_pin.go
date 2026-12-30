// SPDX-License-Identifier: Apache-2.0
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/jamesbraid/podman-xnetd/internal/auth"
	"github.com/jamesbraid/podman-xnetd/internal/reconcile"
	"golang.org/x/sys/unix"
)

type fileIdentity struct {
	Dev uint64 `json:"dev"`
	Ino uint64 `json:"ino"`
}

type pluginNamespaces interface {
	identify(fd, uid int) (fileIdentity, error)
	marker(uid int, name string) (fileIdentity, error)
	pin(path string, fd int) error
	unpin(path string) error
	hasInterface(fd int, name string) (bool, error)
}

type linuxPluginNamespaces struct{}

func (linuxPluginNamespaces) identify(fd, uid int) (fileIdentity, error) {
	owner, err := auth.NamespaceOwner(fd)
	if err != nil {
		return fileIdentity{}, err
	}
	if uid == 0 || owner != uid {
		return fileIdentity{}, errors.New("network namespace owner mismatch")
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return fileIdentity{}, err
	}
	return fileIdentity{Dev: uint64(stat.Dev), Ino: stat.Ino}, nil
}

func validMarker(name string) bool {
	return strings.HasPrefix(name, "netns-") && len(name) > len("netns-") && auth.ValidName(name)
}

func (linuxPluginNamespaces) marker(uid int, name string) (fileIdentity, error) {
	return readPluginMarker(fmt.Sprintf("/run/user/%d", uid), uid, name)
}

func readPluginMarker(runtimeDir string, uid int, name string) (fileIdentity, error) {
	if !validMarker(name) {
		return fileIdentity{}, fmt.Errorf("invalid Podman mountpoint name %q", name)
	}
	root, err := os.OpenRoot(runtimeDir)
	if err != nil {
		return fileIdentity{}, err
	}
	defer root.Close()
	info, err := root.Lstat("netns/" + name)
	if err != nil {
		return fileIdentity{}, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || int(stat.Uid) != uid {
		return fileIdentity{}, errors.New("Podman mountpoint owner or type mismatch")
	}
	return fileIdentity{Dev: uint64(stat.Dev), Ino: stat.Ino}, nil
}

func (linuxPluginNamespaces) pin(path string, fd int) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return unix.Mount(fmt.Sprintf("/proc/self/fd/%d", fd), path, "none", unix.MS_BIND, "")
}

func (linuxPluginNamespaces) unpin(path string) error {
	err := unix.Unmount(path, unix.MNT_DETACH)
	if err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (linuxPluginNamespaces) hasInterface(fd int, name string) (bool, error) {
	ifr, err := unix.NewIfreq(name)
	if err != nil {
		return false, err
	}
	result := make(chan error, 1)
	go func() {
		// Discard the OS thread when it exits in the container namespace.
		runtime.LockOSThread()
		if err := unix.Setns(fd, unix.CLONE_NEWNET); err != nil {
			result <- err
			return
		}
		socket, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
		if err == nil {
			err = unix.IoctlIfreq(socket, unix.SIOCGIFINDEX, ifr)
			unix.Close(socket)
		}
		result <- err
	}()
	err = <-result
	if errors.Is(err, unix.ENODEV) {
		return false, nil
	}
	return err == nil, err
}

func (b *pluginBroker) recover() error {
	dir := filepath.Join(b.stateDir, "plugin")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if id, ok := strings.CutSuffix(entry.Name(), ".json.pending"); ok && auth.ValidID(id) && entry.Type().IsRegular() {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok {
			continue
		}
		if err := b.recoverOne(filepath.Join(dir, entry.Name()), id); err != nil {
			errs = append(errs, fmt.Errorf("recover plugin attachment %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (b *pluginBroker) recoverOne(path, id string) error {
	if !auth.ValidID(id) {
		return errors.New("invalid plugin attachment filename")
	}
	record, err := readPluginAttachment(path, id)
	if err != nil || record == nil {
		return err
	}
	switch record.Phase {
	case reconcile.Pinning, reconcile.Detached:
		return b.remove(path)
	case reconcile.Attached:
		marker, err := b.namespaces.marker(record.OwnerUID, record.MarkerName)
		if err == nil && marker == record.Marker {
			return nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fallthrough
	case reconcile.SettingUp, reconcile.Detaching:
		for network := range record.Options.Networks {
			return b.cleanup(path, network, *record)
		}
	}
	return fmt.Errorf("unknown plugin attachment phase %q", record.Phase)
}
