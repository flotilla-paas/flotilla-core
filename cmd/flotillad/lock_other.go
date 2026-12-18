//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly && !solaris && !windows

package main

import (
	"errors"
	"os"
)

func lockSetupTokenFile(*os.File) error {
	return errors.New("setup token locking is unsupported on this platform")
}

func unlockSetupTokenFile(*os.File) error {
	return nil
}
