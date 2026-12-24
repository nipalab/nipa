//go:build windows

package daemon

import (
	"errors"
	"syscall"
)

// processAlive waits on the process instead of only opening it: Windows keeps
// an exited process openable for as long as any program holds a handle to it.
func processAlive(pid int) bool {
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, syscall.ERROR_ACCESS_DENIED)
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	event, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && event == syscall.WAIT_TIMEOUT
}
