// SPDX-License-Identifier: Apache-2.0
package reconcile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jamesbraid/podman-xnetd/internal/proto"
	"golang.org/x/sys/unix"
)

func TestPinMounted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "netns", "abc")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cid := range []string{"abc", "missing"} {
		if mounted, err := pinMounted(dir, cid); mounted || err != nil {
			t.Fatalf("pin %s mounted=%v, err=%v", cid, mounted, err)
		}
	}

	legacy := "legacy"
	if err := os.Symlink("/proc/self/ns/net", filepath.Join(dir, "netns", legacy)); err != nil {
		t.Fatal(err)
	}
	if err := WriteAttachCfg(dir, legacy, AttachCfg{Networks: []string{"bridge"}}); err != nil {
		t.Fatal(err)
	}
	a := cleanupBackend{
		detach: func(proto.Request) error {
			t.Fatal("startup detached a legacy namespace")
			return nil
		},
		unpin: func(cid string) error {
			if cid == legacy {
				t.Fatal("startup unpinned a legacy namespace")
			}
			return nil
		},
	}
	if err := Reconcile(a, dir); err != nil {
		t.Fatal(err)
	}
}

func TestWriteAndReadAttachCfg(t *testing.T) {
	dir := t.TempDir()
	want := AttachCfg{
		Networks:  []string{"net0", "net1"},
		StaticIPs: map[string][]string{"net0": {"10.0.0.5"}},
	}
	if err := WriteAttachCfg(dir, "cid1", want); err != nil {
		t.Fatalf("WriteAttachCfg: %v", err)
	}
	got, ok, err := ReadAttachCfg(dir, "cid1")
	if err != nil || !ok {
		t.Fatalf("readAttachCfg: ok=%v err=%v", ok, err)
	}
	if len(got.Networks) != 2 || got.Networks[0] != "net0" || got.Networks[1] != "net1" {
		t.Fatalf("networks mismatch: %v", got.Networks)
	}
	if len(got.StaticIPs["net0"]) != 1 || got.StaticIPs["net0"][0] != "10.0.0.5" {
		t.Fatalf("static_ips mismatch: %v", got.StaticIPs)
	}
}

func TestReadAttachCfgMissing(t *testing.T) {
	dir := t.TempDir()
	_, ok, err := ReadAttachCfg(dir, "no-such-cid")
	if err != nil || ok {
		t.Fatalf("expected missing: ok=%v err=%v", ok, err)
	}
}

func TestReadAttachCfgCorrupt(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "cfg"), 0o700)
	os.WriteFile(filepath.Join(dir, "cfg", "bad.json"), []byte("not json"), 0o600)
	_, ok, err := ReadAttachCfg(dir, "bad")
	if err == nil || ok {
		t.Fatalf("expected error for corrupt file: ok=%v err=%v", ok, err)
	}
}

func TestRemoveAttachCfg(t *testing.T) {
	dir := t.TempDir()
	if err := WriteAttachCfg(dir, "c1", AttachCfg{Networks: []string{"net0"}}); err != nil {
		t.Fatalf("WriteAttachCfg: %v", err)
	}
	if err := RemoveAttachCfg(dir, "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfgPath(dir, "c1")); !os.IsNotExist(err) {
		t.Fatal("expected file to be removed")
	}
	// removing non-existent is a no-op
	if err := RemoveAttachCfg(dir, "no-such"); err != nil {
		t.Fatal(err)
	}
}

func TestWriteAttachCfgRoundtrip(t *testing.T) {
	dir := t.TempDir()
	cfg := AttachCfg{Networks: []string{"mynet"}}
	if err := WriteAttachCfg(dir, "abc", cfg); err != nil {
		t.Fatalf("WriteAttachCfg: %v", err)
	}
	data, err := os.ReadFile(cfgPath(dir, "abc"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var got AttachCfg
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(got.Networks) != 1 || got.Networks[0] != "mynet" {
		t.Fatalf("unexpected: %v", got)
	}
}

type cleanupBackend struct {
	detach func(proto.Request) error
	unpin  func(string) error
}

func (a cleanupBackend) Detach(req proto.Request) error { return a.detach(req) }
func (a cleanupBackend) UnpinNetns(cid string) error    { return a.unpin(cid) }

func TestExitedLeader(t *testing.T) {
	const leader = "123 (init) Z 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 "
	if start, err := parseStartTime(leader + "2 0 12345"); err != nil || start != 12345 {
		t.Fatalf("live threads: start=%d err=%v", start, err)
	}
	if _, err := parseStartTime(leader + "1 0 12345"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("last thread exited: %v", err)
	}
}

func TestReconcileProcessIdentity(t *testing.T) {
	dir := t.TempDir()
	fd, err := unix.Open("/proc/self/ns/net", unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	live, err := IdentifyProcess(os.Getpid(), fd)
	if err != nil {
		t.Fatal(err)
	}
	reusedPID := live
	reusedPID.StartTime++
	oldBoot := live
	oldBoot.BootID = "previous boot"
	for cid, process := range map[string]Process{"live": live, "old-pid": reusedPID, "old-boot": oldBoot} {
		if err := WriteAttachCfg(dir, cid, AttachCfg{
			Networks: []string{"bridge"}, Phase: Attached, Process: &process,
		}); err != nil {
			t.Fatal(err)
		}
	}
	removed := make(map[string]bool)
	a := cleanupBackend{
		detach: func(req proto.Request) error {
			removed[req.ContainerID] = true
			return nil
		},
		unpin: func(string) error { return nil },
	}
	if err := Reconcile(a, dir); err != nil {
		t.Fatal(err)
	}
	if err := Poststop(a, dir, "live"); err != nil {
		t.Fatal(err)
	}
	if removed["live"] || !removed["old-pid"] || !removed["old-boot"] {
		t.Fatalf("detached %v", removed)
	}
}

func TestCleanupRetries(t *testing.T) {
	for _, releasedFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "before lease release", true: "after lease release"}[releasedFirst], func(t *testing.T) {
			dir := t.TempDir()
			cid := "container"
			cfg := AttachCfg{
				Phase: SettingUp, Networks: []string{"bridge"},
				StaticIPs: map[string][]string{"bridge": {"10.0.0.5"}},
			}
			if err := WriteAttachCfg(dir, cid, cfg); err != nil {
				t.Fatal(err)
			}
			var pinRemoved bool
			allocated := true
			failDetach := true
			leaseRequired := true
			failUnpin := true
			var detachCalls, unpinCalls int
			a := cleanupBackend{
				detach: func(req proto.Request) error {
					detachCalls++
					if req.ContainerID != cid || len(req.Networks) != 1 || req.Networks[0] != "bridge" {
						t.Fatalf("detach options: %+v", req)
					}
					if len(req.StaticIPs) > 0 {
						t.Fatalf("retry could release a reassigned IP: %v", req.StaticIPs)
					}
					if !allocated && leaseRequired {
						return errors.New("backend requires an assigned IP")
					}
					if !failDetach || releasedFirst {
						allocated = false
					}
					if failDetach {
						return errors.New("backend teardown failed")
					}
					return nil
				},
				unpin: func(string) error {
					unpinCalls++
					if failUnpin {
						return errors.New("unpin failed")
					}
					pinRemoved = true
					return nil
				},
			}
			if err := Cleanup(a, dir, cid); err == nil || unpinCalls != 0 || allocated == releasedFirst {
				t.Fatalf("first cleanup: err=%v unpin calls=%d allocated=%v", err, unpinCalls, allocated)
			}
			if got, ok, err := ReadAttachCfg(dir, cid); err != nil || !ok || got.Phase != Detaching {
				t.Fatalf("first cleanup lost intent: %+v found=%v err=%v", got, ok, err)
			}
			failDetach = false
			if releasedFirst {
				if err := Reconcile(a, dir); err == nil || unpinCalls != 0 {
					t.Fatalf("retry with no lease: err=%v unpin calls=%d", err, unpinCalls)
				}
				if got, ok, err := ReadAttachCfg(dir, cid); err != nil || !ok || got.Phase != Detaching {
					t.Fatalf("ambiguous retry lost intent: %+v found=%v err=%v", got, ok, err)
				}
				leaseRequired = false
			}
			if err := Reconcile(a, dir); err == nil || allocated || unpinCalls != 1 {
				t.Fatalf("retry: err=%v detach calls=%d allocated=%v unpin calls=%d", err, detachCalls, allocated, unpinCalls)
			}
			if got, ok, err := ReadAttachCfg(dir, cid); err != nil || !ok || got.Phase != Detached {
				t.Fatalf("unpin failure lost detach progress: %+v found=%v err=%v", got, ok, err)
			}
			failUnpin = false
			before := detachCalls
			if err := Reconcile(a, dir); err != nil || detachCalls != before || !pinRemoved {
				t.Fatalf("retry after unpin failure: err=%v detach calls=%d pin removed=%v", err, detachCalls, pinRemoved)
			}
			if _, ok, err := ReadAttachCfg(dir, cid); err != nil || ok {
				t.Fatalf("retry left attach record: ok=%v err=%v", ok, err)
			}
		})
	}
}

func TestInterruptedWrite(t *testing.T) {
	dir := t.TempDir()
	if err := WriteAttachCfg(dir, "app", AttachCfg{Phase: Pinning}); err != nil {
		t.Fatal(err)
	}
	pending := cfgPath(dir, "app") + ".pending"
	if err := os.WriteFile(pending, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	a := cleanupBackend{unpin: func(string) error { return nil }}
	if err := Reconcile(a, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pending); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending file: %v", err)
	}
}
