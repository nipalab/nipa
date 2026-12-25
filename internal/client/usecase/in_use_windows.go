//go:build windows

package usecase

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// filesCanBeHeld: another program's open handle can keep a file from being
// replaced, deleted or read.
const filesCanBeHeld = true

const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

// isFileInUse reports an error that can only mean another program holds the
// file, or a part of it.
func isFileInUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_USER_MAPPED_FILE)
}

// mayBeInUse adds "access denied": what renaming over an open file gives,
// but missing permissions too. heldOpen tells the two apart.
func mayBeInUse(err error) bool {
	return isFileInUse(err) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

// heldOpen reports whether another program keeps the file at path from being
// replaced: it has it open without sharing deletion, or runs it (a program or
// a loaded library, which Windows lets others open for deletion but not
// replace). A missing file, a folder or one the user may not open is not held.
func heldOpen(path string) bool {
	h, err := openShared(path, windows.DELETE|windows.GENERIC_READ)
	if err != nil {
		return isFileInUse(err)
	}
	f := os.NewFile(uintptr(h), path)
	var magic [2]byte
	_, err = io.ReadFull(f, magic[:])
	_ = f.Close()
	if err != nil || string(magic[:]) != "MZ" {
		return false
	}
	return runningImage(path)
}

// runningImage reports whether an executable file is loaded: Windows refuses
// to open it for writing then. A read-only one is made writable for the check,
// which would fail for that reason alone.
func runningImage(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.Mode().Perm()&0o200 == 0 {
		if err := os.Chmod(path, info.Mode().Perm()|windowsOwnerWrite); err != nil {
			return false
		}
		defer func() { _ = os.Chmod(path, info.Mode().Perm()) }()
	}
	h, err := openShared(path, windows.FILE_WRITE_DATA)
	if err != nil {
		return isFileInUse(err)
	}
	_ = windows.CloseHandle(h)
	return false
}

func openShared(path string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(p, access, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}
