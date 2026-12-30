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
	cfg := Config{Users: map[string][]string{me.Username: {"lan"}, "no-such-user-xnetd": {"dmz"}}}
	set, err := cfg.ResolvePolicy()
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, ok := set[wantUID]; !ok || len(set) != 1 || !set[wantUID]["lan"] || set[wantUID]["dmz"] {
		t.Fatalf("set=%v want {%d}", set, wantUID)
	}
}

func TestPolicyDeniesByDefault(t *testing.T) {
	for _, users := range []map[string][]string{nil, {"no-such-user-xnetd": {"lan"}}} {
		p, err := (&Config{Users: users}).ResolvePolicy()
		if err != nil || len(p) != 0 {
			t.Fatalf("policy=%v err=%v", p, err)
		}
	}
}
