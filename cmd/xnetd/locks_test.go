// SPDX-License-Identifier: Apache-2.0
package main

import (
	"sync"
	"testing"
)

func TestCidLocksStableIdentity(t *testing.T) {
	l := newCidLocks()
	first, waiting, other := l.get("c1"), l.get("c1"), l.get("c2")
	if first != waiting || other == first {
		t.Fatal("lock identity wrong")
	}
	l.put("c1", first)
	if l.m["c1"] != waiting {
		t.Fatal("dropped a lock with a waiter")
	}
	l.put("c1", waiting)
	l.put("c2", other)
	if len(l.m) != 0 {
		t.Fatal("idle lock retained")
	}
}
func TestCidLocksConcurrent(t *testing.T) {
	l := newCidLocks()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); m := l.get("same"); m.Lock(); m.Unlock(); l.put("same", m) }()
	}
	wg.Wait()
	if len(l.m) != 0 {
		t.Fatalf("retained %d idle locks", len(l.m))
	}
}
