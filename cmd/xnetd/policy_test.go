// SPDX-License-Identifier: Apache-2.0
package main

import (
	"strings"
	"testing"

	"github.com/jamesbraid/podman-xnetd/internal/config"
	"github.com/jamesbraid/podman-xnetd/internal/proto"
	"github.com/jamesbraid/podman-xnetd/internal/reconcile"
)

func TestAccountPolicy(t *testing.T) {
	id := strings.Repeat("ab", 32)
	s := server{locks: newCidLocks(), stateDir: t.TempDir(), allowed: config.Policy{101: {"blue": true}, 102: {"red": true}}}
	req := proto.Request{Action: "attach", ContainerID: id, Networks: []string{"blue", "red"}}
	if r := s.handleRequest(101, req, -1); r.Error != "network not allowed" {
		t.Fatalf("mixed networks: %+v", r)
	}
	req.Networks = []string{"blue"}
	if r := s.handleRequest(101, req, -1); r.Error != "expected a network namespace" {
		t.Fatalf("allowed network: %+v", r)
	}
	owner := 101
	if err := reconcile.WriteAttachCfg(s.stateDir, id, reconcile.AttachCfg{OwnerUID: &owner, Networks: req.Networks}); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"attach", "detach"} {
		req.Action = action
		if r := s.handleRequest(102, req, -1); r.Error != "attachment owner mismatch" {
			t.Fatalf("%s: %+v", action, r)
		}
	}
	if err := reconcile.WriteAttachCfg(s.stateDir, id, reconcile.AttachCfg{Networks: req.Networks}); err != nil {
		t.Fatal(err)
	}
	if r := s.handleRequest(101, req, -1); r.Error != "attachment owner mismatch" {
		t.Fatalf("legacy record: %+v", r)
	}
}
