// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jamesbraid/podman-xnetd/internal/auth"
	"github.com/jamesbraid/podman-xnetd/internal/config"
	"github.com/jamesbraid/podman-xnetd/internal/proto"
	"github.com/jamesbraid/podman-xnetd/internal/reconcile"
	"go.podman.io/common/libnetwork/types"
	"golang.org/x/sys/unix"
)

func TestRunVersion(t *testing.T) {
	version = "1.2.3"
	var buf bytes.Buffer
	if code := run([]string{"--version"}, &buf); code != 0 || strings.TrimSpace(buf.String()) != "1.2.3" {
		t.Fatalf("code=%d out=%q", code, buf.String())
	}
}
func TestRunBadFlag(t *testing.T) {
	var buf bytes.Buffer
	if run([]string{"--nope"}, &buf) != 2 {
		t.Fatal("bad flag should return 2")
	}
}

type setupBackend struct {
	setup func()
	err   error
}

func (a setupBackend) HasLease(proto.Request) (bool, error) { return false, nil }
func (a setupBackend) PinNetns(int, string) (string, error) { return "pin", nil }
func (a setupBackend) UnpinNetns(string) error              { return nil }
func (a setupBackend) Detach(proto.Request) error           { return errors.New("unexpected teardown") }
func (a setupBackend) Attach(proto.Request) (map[string]types.StatusBlock, error) {
	a.setup()
	return nil, a.err
}

func TestAttachPersistsIntentBeforeSetup(t *testing.T) {
	fd, err := unix.Open("/proc/self/ns/net", unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	uid, err := auth.NamespaceOwner(fd)
	if err != nil {
		t.Fatal(err)
	}
	req := proto.Request{
		Action: "attach", ContainerID: strings.Repeat("a0", 32), Networks: []string{"bridge"}, Pid: os.Getpid(),
	}
	dir := t.TempDir()
	srv := &server{stateDir: dir, locks: newCidLocks(), allowed: config.Policy{uid: {"bridge": true}}}
	calls := 0
	a := setupBackend{setup: func() {
		calls++
		cfg, found, err := reconcile.ReadAttachCfg(dir, req.ContainerID)
		if err != nil || !found || cfg.OwnerUID == nil || *cfg.OwnerUID != uid || cfg.Phase != reconcile.SettingUp || len(cfg.Networks) != 1 || cfg.Networks[0] != "bridge" {
			t.Fatalf("setup intent: cfg=%+v found=%v err=%v", cfg, found, err)
		}
	}}
	cfgDir := filepath.Join(dir, "cfg")
	if err := os.Symlink("/proc", cfgDir); err != nil {
		t.Fatal(err)
	}
	srv.att = a
	if resp := srv.handleRequest(uid, req, fd); resp.OK || !strings.Contains(resp.Error, "persist attach intent") || calls != 0 {
		t.Fatalf("unwritable record: resp=%+v setup calls=%d", resp, calls)
	}
	if err := os.Remove(cfgDir); err != nil {
		t.Fatal(err)
	}

	a.err = errors.New("IP already allocated")
	srv.att = a
	if resp := srv.handleRequest(uid, req, fd); resp.OK || resp.Error != "attach: IP already allocated" {
		t.Fatalf("setup failure: %+v", resp)
	}
	if cfg, found, err := reconcile.ReadAttachCfg(dir, req.ContainerID); err != nil || found {
		t.Fatalf("setup failure left state: cfg=%+v found=%v err=%v", cfg, found, err)
	}

	a.err = nil
	srv.att = a
	for i := 0; i < 2; i++ {
		if resp := srv.handleRequest(uid, req, fd); !resp.OK {
			t.Fatalf("attach: %+v", resp)
		}
	}
	if cfg, found, err := reconcile.ReadAttachCfg(dir, req.ContainerID); err != nil || !found || cfg.Phase != reconcile.Attached || calls != 2 {
		t.Fatalf("completed attach: cfg=%+v found=%v err=%v setup calls=%d", cfg, found, err, calls)
	}
}
