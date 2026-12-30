// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

func ValidName(name string) bool { return name == "" || validName.MatchString(name) }

func ValidID(id string) bool {
	if len(id) != 64 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func NamespaceOwner(fd int) (int, error) {
	kind, err := unix.IoctlRetInt(fd, unix.NS_GET_NSTYPE)
	if err != nil || kind != unix.CLONE_NEWNET {
		return -1, fmt.Errorf("expected a network namespace")
	}
	userns, err := unix.IoctlRetInt(fd, unix.NS_GET_USERNS)
	if err != nil {
		return -1, err
	}
	defer unix.Close(userns)
	owner, err := unix.IoctlGetUint32(userns, unix.NS_GET_OWNER_UID)
	return int(owner), err
}
