// SPDX-License-Identifier: Apache-2.0
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func writeResolvConf(dir *os.File, rootfs, data string) error {
	if data == "" || rootfs == "" || dir == nil {
		return nil
	}
	ns := fmt.Sprintf("/proc/self/fd/%d/", dir.Fd())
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
		args = append(args, "--user=/proc/self/fd/3/user")
	}
	args = append(args, "--mount=/proc/self/fd/3/mnt", "/usr/bin/tee", filepath.Join(rootfs, "etc", "resolv.conf"))
	cmd := exec.Command("/usr/bin/nsenter", args...)
	cmd.ExtraFiles = []*os.File{dir}
	cmd.Stdin = strings.NewReader(data)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("write resolv.conf: %w: %s", err, out)
	}
	return nil
}
