//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package main

import (
	"errors"

	"golang.org/x/sys/unix"
)

func isTerminalFd(fd uintptr) (bool, error) {
	_, err := unix.IoctlGetTermios(int(fd), unix.TIOCGETA)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EINVAL) {
		return false, nil
	}
	return false, err
}
