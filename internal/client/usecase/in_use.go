package usecase

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
)

// Windows refuses to replace, rename or delete a file another program holds
// open without sharing deletion, and to read one held exclusively. Scanners,
// indexers and build tools do that for moments, editors for as long as the
// file is open. The helpers here wait the moments out and name the file for
// the rest. Other systems have no such locks: there they do nothing.

// inUseBackoff are the pauses between tries of a step refused because a file
// is in use, about 1.4 seconds together.
var inUseBackoff = []time.Duration{
	10 * time.Millisecond, 20 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond,
	200 * time.Millisecond, 400 * time.Millisecond, 600 * time.Millisecond,
}

// retryInUse runs step again, after short pauses, while it fails the way a
// file held open by another program makes it fail.
func retryInUse(step func() error) error {
	err := step()
	for _, pause := range inUseBackoff {
		if err == nil || !mayBeInUse(err) {
			return err
		}
		time.Sleep(pause)
		err = step()
	}
	return err
}

// writeError explains a failed replacement or removal of a working file: one
// another program holds open becomes a user error that names it, anything
// else is returned as it is. verb is what could not be done.
func writeError(root, verb, path string, err error) error {
	if err == nil || !mayBeInUse(err) || (!isFileInUse(err) && !heldOpen(diskPath(root, path))) {
		return err
	}
	return inUseError(fmt.Sprintf("cannot %s %q: another program has it open", verb, displayPath(root, path)), err)
}

// removeError is writeError for a removal; any other error gets the path too.
func removeError(root, path string, err error) error {
	if held := writeError(root, "remove", path, err); !errors.Is(err, held) {
		return held
	}
	return fmt.Errorf("remove %s: %w", displayPath(root, path), err)
}

// readError is writeError for a file that could not be read.
func readError(root, path string, err error) error {
	if err == nil || !isFileInUse(err) {
		return err
	}
	return inUseError(fmt.Sprintf("cannot read %q: another program has it open and locked", displayPath(root, path)), err)
}

const inUseAdvice = "close the program using it, then run the command again"

func inUseError(message string, cause error) error {
	err := clientDomain.NewUserError(message+"; "+inUseAdvice).WithHint(inUseAdvice, "")
	err.Cause = cause
	return err
}

// checkReplaceable refuses an operation while a working file it is about to
// replace or delete is held open by another program, so it stops before the
// first write instead of between two files. Files in use for a moment are
// waited for. unchanged tells the user that nothing was written yet. It costs
// one open per existing file on Windows and nothing elsewhere.
func checkReplaceable(ctx context.Context, root string, paths []string, unchanged bool) error {
	if !filesCanBeHeld || len(paths) == 0 {
		return nil
	}
	held := paths
	for try := 0; ; try++ {
		var (
			mu   sync.Mutex
			busy []string
		)
		if err := runPool(ctx, held, func(p string) error {
			if heldOpen(diskPath(root, p)) {
				mu.Lock()
				busy = append(busy, p)
				mu.Unlock()
			}
			return nil
		}); err != nil {
			return err
		}
		if len(busy) == 0 {
			return nil
		}
		if held = busy; try == len(inUseBackoff) {
			break
		}
		time.Sleep(inUseBackoff[try])
	}
	sort.Strings(held)
	var b strings.Builder
	fmt.Fprintf(&b, "%d file(s) to replace or delete are open in another program:", len(held))
	for i, p := range held {
		if i == maxListedLocalChanges {
			fmt.Fprintf(&b, "\n  ... and %d more", len(held)-i)
			break
		}
		b.WriteString("\n  " + displayPath(root, p))
	}
	advice := "close the programs using them, then run the command again"
	if unchanged {
		b.WriteString("\nnothing was changed; " + advice)
	} else {
		b.WriteString("\n" + advice)
	}
	return clientDomain.NewUserError(b.String()).WithHint(advice, "")
}

// syncPaths lists the working files a sync replaces and deletes.
func syncPaths(writes []materializedFile, removals []clientDomain.SnapshotFile) []string {
	if !filesCanBeHeld {
		return nil
	}
	paths := make([]string, 0, len(writes)+len(removals))
	for _, f := range writes {
		paths = append(paths, f.Path)
	}
	for _, f := range removals {
		paths = append(paths, f.Path)
	}
	return paths
}
