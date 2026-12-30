// SPDX-License-Identifier: Apache-2.0
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func writeResolvConf(pid int, rootfs, data string) error {
	if data == "" || rootfs == "" || pid <= 0 {
		return nil
	}
	ns := fmt.Sprintf("/proc/%d/ns/", pid)
	current, err := os.Stat("/proc/self/ns/user")
	if err != nil {
		return err
	}
	target, err := os.Stat(ns + "user")
	if err != nil {
		return err
	}
	var args []string
	if !os.SameFile(current, target) {
		args = append(args, "--user="+ns+"user")
	}
	args = append(args, "--mount="+ns+"mnt", "sh", "-c", `cat > "$1"`, "oci-hook", filepath.Join(rootfs, "etc", "resolv.conf"))
	cmd := exec.Command("nsenter", args...)
	cmd.Stdin = strings.NewReader(data)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("write resolv.conf: %w: %s", err, out)
	}
	return nil
}
