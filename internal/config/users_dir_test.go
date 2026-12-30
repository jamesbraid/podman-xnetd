// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"testing"
)

func usersDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestUsersDir(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := strconv.Atoi(me.Uid)
	mine := me.Username + ".toml"
	for _, tc := range []struct {
		name    string
		users   map[string][]string
		files   map[string]string
		entries int
		permits bool
	}{
		{"grants", nil, map[string]string{mine: `networks = ["lan"]`}, 1, true},
		{"broken file grants nothing", nil, map[string]string{mine: `networks = ["lan"`}, 0, false},
		{"unknown key grants nothing", nil, map[string]string{mine: "networks = [\"lan\"]\nadmin = true"}, 0, false},
		{"empty network grants nothing", nil, map[string]string{mine: `networks = ["lan", ""]`}, 0, false},
		{"broken neighbour is skipped", nil, map[string]string{mine: `networks = ["lan"]`, "aaa.toml": "x"}, 1, true},
		{"unknown account is skipped", nil, map[string]string{mine: `networks = ["lan"]`, "no-such-user-xnetd.toml": `networks = ["lan"]`}, 1, true},
		{"other files are ignored", nil, map[string]string{mine + ".partial": `networks = ["lan"]`}, 0, false},
		{"named twice gets nothing", map[string][]string{me.Username: {"lan"}}, map[string]string{mine: `networks = ["lan"]`}, 0, false},
		{"malformed duplicate", map[string][]string{me.Username: {"lan"}}, map[string]string{mine: `networks = ["lan"`}, 0, false},
		{"empty list", nil, map[string]string{mine: `networks = []`}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := (&Config{Users: tc.users, UsersDir: usersDir(t, tc.files)}).ResolvePolicy()
			if err != nil {
				t.Fatal(err)
			}
			if len(policy) != tc.entries || policy.Permits(uid, []string{"lan"}) != tc.permits {
				t.Fatalf("policy=%v, want %d entries and permits=%v", policy, tc.entries, tc.permits)
			}
		})
	}
}

func TestUsersDirMissing(t *testing.T) {
	policy, err := (&Config{UsersDir: filepath.Join(t.TempDir(), "none")}).ResolvePolicy()
	if err != nil || len(policy) != 0 {
		t.Fatalf("policy=%v err=%v", policy, err)
	}
}

func TestGrantPermissions(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir := usersDir(t, nil)
	name := filepath.Join(dir, me.Username+".toml")
	cfg := Config{UsersDir: dir}
	target := writeTOML(t, `networks = ["lan"]`)
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
	if p, err := cfg.ResolvePolicy(); err != nil || len(p) != 0 {
		t.Fatalf("symlink: %v %v", p, err)
	}
	if err := os.Rename(target, name); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0664); err != nil {
		t.Fatal(err)
	}
	if p, err := cfg.ResolvePolicy(); err != nil || len(p) != 0 {
		t.Fatalf("writable file: %v %v", p, err)
	}
	if err := os.Chmod(name, 0644); err != nil {
		t.Fatal(err)
	}
	if p, err := cfg.ResolvePolicy(); err != nil || !p[os.Getuid()]["lan"] {
		t.Fatalf("trusted file: %v %v", p, err)
	}
	if err := os.Chmod(dir, 0775); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ResolvePolicy(); err == nil {
		t.Fatal("writable directory accepted")
	}
}
