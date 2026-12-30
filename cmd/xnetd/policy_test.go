// SPDX-License-Identifier: Apache-2.0
package main

import (
	"os"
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

func TestRejectedRequestsLeaveNoState(t *testing.T) {
	dir := t.TempDir()
	s := server{locks: newCidLocks(), stateDir: dir, allowed: config.Policy{101: {"blue": true}}}
	id := strings.Repeat("ab", 32)
	for _, req := range []proto.Request{
		{Action: "attach", ContainerID: id[:63]},
		{Action: "attach", ContainerID: id, ContainerName: "invalid name"},
		{Action: "detach", ContainerID: id},
	} {
		if r := s.handleRequest(101, req, -1); r.OK || r.Error == "" {
			t.Fatalf("accepted %+v", req)
		}
	}
	if len(s.locks.m) != 0 {
		t.Fatal("rejected request retained a lock")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected state %v err=%v", entries, err)
	}
}

type detachBackend struct {
	setupBackend
	got proto.Request
}

func (a *detachBackend) Detach(req proto.Request) error {
	a.got = req
	return nil
}

func TestOwnerCanReleaseSavedNetworkAfterGrantRemoval(t *testing.T) {
	id := strings.Repeat("ce", 32)
	uid := 101
	a := &detachBackend{}
	s := server{locks: newCidLocks(), stateDir: t.TempDir(), allowed: config.Policy{uid: {}}, att: a}
	cfg := reconcile.AttachCfg{OwnerUID: &uid, Networks: []string{"blue"}, Phase: reconcile.Detaching}
	if err := reconcile.WriteAttachCfg(s.stateDir, id, cfg); err != nil {
		t.Fatal(err)
	}
	r := s.handleRequest(uid, proto.Request{Action: "detach", ContainerID: id, Networks: []string{"red"}}, -1)
	if !r.OK || len(a.got.Networks) != 1 || a.got.Networks[0] != "blue" {
		t.Fatalf("reply=%+v detached=%+v", r, a.got)
	}
}
