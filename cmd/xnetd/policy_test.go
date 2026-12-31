// SPDX-License-Identifier: Apache-2.0
package main

import (
	"os"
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
