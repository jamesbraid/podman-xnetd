// SPDX-License-Identifier: Apache-2.0
package attach

import (
	"bytes"
	"fmt"
	"sort"

	"go.podman.io/common/libnetwork/types"
)

const resolvSearchDomain = "dns.podman"

// RenderResolvConf builds resolv.conf: deduped nameservers in first-seen order
// (networks visited sorted for determinism) + the podman search domain.
func RenderResolvConf(status map[string]types.StatusBlock) []byte {
	names := make([]string, 0, len(status))
	for n := range status {
		names = append(names, n)
	}
	sort.Strings(names)
	seen := map[string]struct{}{}
	var buf bytes.Buffer
	for _, n := range names {
		for _, ip := range status[n].DNSServerIPs {
			s := ip.String()
			if _, dup := seen[s]; dup {
				continue
			}
			seen[s] = struct{}{}
			fmt.Fprintf(&buf, "nameserver %s\n", s)
		}
	}
	if len(seen) == 0 {
		return nil
	}
	fmt.Fprintf(&buf, "search %s\n", resolvSearchDomain)
	return buf.Bytes()
}
