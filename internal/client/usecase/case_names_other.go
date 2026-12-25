//go:build !windows

package usecase

// hasEntryNamed is a shortcut only Windows has; the caller lists the folder.
func hasEntryNamed(string, string) bool { return false }
