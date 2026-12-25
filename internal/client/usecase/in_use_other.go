//go:build !windows

package usecase

// filesCanBeHeld: an open file can be replaced, deleted and read here.
const filesCanBeHeld = false

func isFileInUse(error) bool { return false }

func mayBeInUse(error) bool { return false }

func heldOpen(string) bool { return false }
