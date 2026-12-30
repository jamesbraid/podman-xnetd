// SPDX-License-Identifier: Apache-2.0
package attach

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// PinNetns bind-mounts the received netns fd to a stable path.
func (a *Attacher) PinNetns(fd int, cid string) (string, error) {
	dst := a.netnsPath(cid)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		return "", err
	}
	f.Close()
	src := fmt.Sprintf("/proc/self/fd/%d", fd)
	if err := unix.Mount(src, dst, "none", unix.MS_BIND, ""); err != nil {
		_ = os.Remove(dst)
		return "", fmt.Errorf("attach: bind netns %s: %w", dst, err)
	}
	return dst, nil
}

// UnpinNetns unmounts and removes the pinned netns for cid.
func (a *Attacher) UnpinNetns(cid string) error {
	dst := a.netnsPath(cid)
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	err := unix.Unmount(dst, unix.MNT_DETACH)
	if err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
		return err
	}
	err = os.Remove(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
