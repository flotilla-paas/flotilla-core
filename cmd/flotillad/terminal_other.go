//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package main

func isTerminalFd(uintptr) (bool, error) {
	return false, nil
}
