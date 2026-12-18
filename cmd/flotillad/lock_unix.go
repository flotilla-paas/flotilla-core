//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris

package main

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func lockSetupTokenFile(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return errSetupTokenLockBusy
	}
	return err
}

func unlockSetupTokenFile(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_UN)
}
