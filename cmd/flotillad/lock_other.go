//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly && !solaris && !windows

package main

import "os"

func lockSetupTokenFile(*os.File) error {
	return nil
}

func unlockSetupTokenFile(*os.File) error {
	return nil
}
