// SPDX-License-Identifier: Apache-2.0
package deploy

import (
	"os"
	"strings"
	"testing"
)

func TestDriverSocket(t *testing.T) {
	data, err := os.ReadFile("xnetd.socket")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "ListenStream=/var/lib/xnetd/sock\n") {
		t.Fatal("socket must be reachable outside Podman's private /run")
	}
}
