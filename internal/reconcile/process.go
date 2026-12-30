// SPDX-License-Identifier: Apache-2.0
package reconcile

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type Process struct {
	PID       int    `json:"pid"`
	StartTime uint64 `json:"start_time"`
	BootID    string `json:"boot_id"`
}

func bootID() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(data)), err
}

func openProcess(pid int) (int, error) {
	return unix.Open(fmt.Sprintf("/proc/%d", pid), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
}

func processStart(fd int) (uint64, error) {
	// Use the open task directory so procfs cannot resolve a recycled PID.
	data, err := os.ReadFile(fmt.Sprintf("/proc/self/fd/%d/stat", fd))
	if err != nil {
		return 0, err
	}
	return parseStartTime(string(data))
}

func parseStartTime(stat string) (uint64, error) {
	end := strings.LastIndexByte(stat, ')')
	fields := strings.Fields(stat[end+1:])
	if end == -1 || len(fields) < 20 {
		return 0, errors.New("malformed process stat")
	}
	// The thread-group leader can exit while other threads still use the network.
	if (fields[0] == "Z" || fields[0] == "X") && fields[17] == "1" {
		return 0, os.ErrNotExist
	}
	return strconv.ParseUint(fields[19], 10, 64)
}

// IdentifyProcess records the OCI init's identity and verifies the passed namespace.
func IdentifyProcess(pid, netnsFD int) (Process, error) {
	fd, err := openProcess(pid)
	if err != nil {
		return Process{}, err
	}
	defer unix.Close(fd)
	var actual, passed unix.Stat_t
	if err := unix.Fstatat(fd, "ns/net", &actual, 0); err != nil {
		return Process{}, err
	}
	if err := unix.Fstat(netnsFD, &passed); err != nil {
		return Process{}, err
	}
	if actual.Dev != passed.Dev || actual.Ino != passed.Ino {
		return Process{}, errors.New("namespace does not match container process")
	}
	start, err := processStart(fd)
	if err != nil {
		return Process{}, err
	}
	boot, err := bootID()
	if err != nil {
		return Process{}, err
	}
	return Process{PID: pid, StartTime: start, BootID: boot}, nil
}

func (p Process) alive() (bool, error) {
	if p.PID <= 0 || p.BootID == "" {
		return false, errors.New("incomplete process identity")
	}
	boot, err := bootID()
	if err != nil || boot != p.BootID {
		return false, err
	}
	fd, err := openProcess(p.PID)
	if err != nil {
		return false, processError(err)
	}
	defer unix.Close(fd)
	start, err := processStart(fd)
	return err == nil && start == p.StartTime, processError(err)
}

func processError(err error) error {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
		return nil
	}
	return err
}
