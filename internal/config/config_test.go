// SPDX-License-Identifier: Apache-2.0
package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTOML(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "xnetd.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadValid(t *testing.T) {
	p := writeTOML(t, `
[users]
alice = ["blue"]
bob = []
[paths]
netavark = "/usr/lib/podman/netavark"
aardvark = "/usr/lib/podman/aardvark-dns"
[libnetwork]
network_config_dir = "/etc/containers/networks"
network_run_dir = "/run/containers/networks"
[runtime]
state_dir = "/run/xnetd"
socket = "/var/lib/xnetd/sock"
`)
	got, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := &Config{
		Users:      map[string][]string{"alice": {"blue"}, "bob": {}},
		Paths:      PathsConfig{Netavark: "/usr/lib/podman/netavark", Aardvark: "/usr/lib/podman/aardvark-dns"},
		Libnetwork: LibnetworkConfig{NetworkConfigDir: "/etc/containers/networks", NetworkRunDir: "/run/containers/networks"},
		Runtime:    RuntimeConfig{StateDir: "/run/xnetd", Socket: "/var/lib/xnetd/sock"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mismatch\n got %+v\n want %+v", got, want)
	}
}

func TestLoadRejectsUnknownKey(t *testing.T) {
	p := writeTOML(t, "bogus_key = \"nope\"\n")
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), "bogus_key") {
		t.Fatalf("want strict error naming bogus_key, got %v", err)
	}
}

func TestRejectUnscopedUsers(t *testing.T) {
	_, err := Load(writeTOML(t, `allowed_users = ["alice"]`))
	if err == nil || !strings.Contains(err.Error(), "allowed_users") {
		t.Fatalf("legacy configuration: %v", err)
	}
}
