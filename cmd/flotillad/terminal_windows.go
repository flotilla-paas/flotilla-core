//go:build windows

package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

func isTerminalFd(fd uintptr) (bool, error) {
	var mode uint32
	err := windows.GetConsoleMode(windows.Handle(fd), &mode)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_INVALID_HANDLE) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		return false, nil
	}
	return false, err
}
