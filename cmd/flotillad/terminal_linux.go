//go:build linux

package main

import (
	"errors"

	"golang.org/x/sys/unix"
)

func isTerminalFd(fd uintptr) (bool, error) {
	_, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EINVAL) {
		return false, nil
	}
	return false, err
}
