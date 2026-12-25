//go:build windows

package usecase

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// hasEntryNamed reports whether the folder dir holds an entry spelled exactly
// name, without listing the folder. False means "not known": the caller lists
// the folder.
func hasEntryNamed(dir, name string) bool {
	if strings.ContainsAny(name, `*?<>"`) {
		return false
	}
	p, err := windows.UTF16PtrFromString(filepath.Join(dir, name))
	if err != nil {
		return false
	}
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(p, &data)
	if err != nil {
		return false
	}
	_ = windows.FindClose(h)
	return windows.UTF16ToString(data.FileName[:]) == name
}
