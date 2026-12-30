// SPDX-License-Identifier: Apache-2.0
package main

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jamesbraid/podman-xnetd/internal/config"
	"github.com/jamesbraid/podman-xnetd/internal/proto"
)

func TestRejectedRequestsLeaveNoState(t *testing.T) {
	dir := t.TempDir()
	s := server{plugin: &pluginBroker{locks: newCidLocks(), stateDir: dir, namespaces: linuxPluginNamespaces{}}, allowed: config.Policy{101: {"blue": true}}}
	id := strings.Repeat("ab", 32)
	for _, req := range []proto.Request{
		{Action: "plugin-setup", ContainerID: id[:63]},
		{Action: "plugin-setup", ContainerID: id, ContainerName: "invalid name"},
		{Action: "detach", ContainerID: id},
		{Action: "attach", ContainerID: id},
		{Action: "plugin-setup", ContainerID: id, Plugin: &proto.PluginNetwork{Network: "blue", Marker: "netns-test"}},
	} {
		if r := s.handleRequest(101, req, -1); r.OK || r.Error == "" {
			t.Fatalf("accepted %+v", req)
		}
	}
	if len(s.plugin.locks.m) != 0 {
		t.Fatal("rejected request retained a lock")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected state %v err=%v", entries, err)
	}
}

func TestReloadUsersDir(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	uid := os.Getuid()
	root := t.TempDir()
	grantDir := filepath.Join(root, "grants")
	configPath := filepath.Join(root, "config.toml")
	if err := os.WriteFile(configPath, []byte(fmt.Sprintf("users_dir = %q\n", grantDir)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(grantDir, 0755); err != nil {
		t.Fatal(err)
	}
	grant := filepath.Join(grantDir, me.Username+".toml")
	if err := os.WriteFile(grant, []byte(`networks = ["blue"]`), 0644); err != nil {
		t.Fatal(err)
	}
	s := &server{}
	s.reload(configPath)
	if !s.allowedSet()[uid]["blue"] {
		t.Fatal("grant missing after reload")
	}
	if err := os.Chmod(grantDir, 0775); err != nil {
		t.Fatal(err)
	}
	s.reload(configPath)
	if !s.allowedSet()[uid]["blue"] {
		t.Fatal("failed reload replaced the active policy")
	}
	if err := os.Chmod(grantDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(grant); err != nil {
		t.Fatal(err)
	}
	s.reload(configPath)
	if _, ok := s.allowedSet()[uid]; ok {
		t.Fatal("removed grant still active")
	}
}
