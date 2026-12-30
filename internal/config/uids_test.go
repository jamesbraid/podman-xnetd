// SPDX-License-Identifier: Apache-2.0
package config

import (
	"os/user"
	"strconv"
	"testing"
)

func TestResolvePolicyCurrentUser(t *testing.T) {
	me, _ := user.Current()
	wantUID, _ := strconv.Atoi(me.Uid)
	cfg := Config{AllowedUsers: []string{me.Username}, AllowedNetworks: map[string][]string{me.Username: {"lan"}}}
	set, err := cfg.ResolvePolicy()
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, ok := set[wantUID]; !ok || len(set) != 1 || !set[wantUID]["lan"] || set[wantUID]["dmz"] {
		t.Fatalf("set=%v want {%d}", set, wantUID)
	}
}

func TestResolvePolicyUnknown(t *testing.T) {
	if _, err := (&Config{AllowedUsers: []string{"no-such-user-xnetd"}}).ResolvePolicy(); err == nil {
		t.Fatal("expected error for unknown user")
	}
}

func TestMissingNetworkPolicy(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&Config{AllowedUsers: []string{me.Username}}).ResolvePolicy(); err == nil {
		t.Fatal("missing policy accepted")
	}
}
