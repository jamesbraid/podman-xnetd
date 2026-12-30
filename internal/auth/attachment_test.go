// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"os"
	"strings"
	"testing"
)

func TestValidID(t *testing.T) {
	id := strings.Repeat("a0", 32)
	if !ValidID(id) {
		t.Fatal("valid ID rejected")
	}
	for _, bad := range []string{"", id[:63], strings.ToUpper(id), "x" + id[1:], "a/" + id[2:]} {
		if ValidID(bad) {
			t.Errorf("accepted invalid ID %q", bad)
		}
	}
}

func TestNamespaceType(t *testing.T) {
	f, err := os.Open("/proc/self/ns/mnt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := NamespaceOwner(int(f.Fd())); err == nil {
		t.Fatal("expected network namespace type check")
	}
}
