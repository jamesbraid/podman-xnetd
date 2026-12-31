// SPDX-License-Identifier: Apache-2.0
package attach

import (
	"os"
	"testing"

	"github.com/jamesbraid/podman-xnetd/internal/config"
)

func testCfg() *config.Config {
	return &config.Config{
		Paths:      config.PathsConfig{Netavark: "/usr/lib/podman/netavark", Aardvark: "/usr/lib/podman/aardvark-dns"},
		Libnetwork: config.LibnetworkConfig{NetworkConfigDir: "/etc/containers/networks", NetworkRunDir: "/run/containers/networks"},
		Runtime:    config.RuntimeConfig{StateDir: "/run/xnetd", Socket: "/var/lib/xnetd/sock"},
	}
}

func TestNew(t *testing.T) {
	// New constructs libnetwork's netavark backend, which opens the netavark
	// lock under /run/lock — that needs root. The full construction is
	// exercised by the integration harness; skip when not privileged.
	if os.Geteuid() != 0 {
		t.Skip("New opens the netavark lock (needs root); covered by the integration harness")
	}
	a, err := New(testCfg())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if a == nil || a.iface == nil || a.cfg == nil {
		t.Fatal("New returned incomplete Attacher")
	}
}

func TestNewNilConfig(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Fatal("New(nil) should error")
	}
}
