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
	ordinary, err := os.CreateTemp(t.TempDir(), "file")
	if err != nil {
		t.Fatal(err)
	}
	defer ordinary.Close()
	if _, err := NamespaceOwner(int(ordinary.Fd())); err == nil {
		t.Fatal("accepted a regular file")
	}
	f, err := os.Open("/proc/self/ns/mnt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := NamespaceOwner(int(f.Fd())); err == nil {
		t.Fatal("expected network namespace type check")
	}
}

func TestValidName(t *testing.T) {
	for _, name := range []string{"", "api-1.local", "service_2"} {
		if !ValidName(name) {
			t.Errorf("rejected %q", name)
		}
	}
	for _, name := range []string{"a b", "a\nb", "app\n", "-app", "a/b"} {
		if ValidName(name) {
			t.Errorf("accepted %q", name)
		}
	}
}
