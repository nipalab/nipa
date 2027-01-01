package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/diff"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// LineSelection names changed lines of one modified text file by the line
// numbers of its working-copy diff. Hash is the working file's hash that diff
// reported, so lines of a file that changed since are never touched.
type LineSelection struct {
	Path     string
	Hash     string
	OldLines []int // removed lines to bring back
	NewLines []int // added lines to drop
}

// LineUndo is what UndoRestoreLines needs to take back one RestoreLines: the
// content it replaced and the hash of the content it wrote.
type LineUndo struct {
	Path     string
	Hash     serverDomain.Hash
	Previous []byte
}

// RestoreLines discards the selected changed lines of one file and keeps its
// other changes. Like Restore it refuses a file with staged changes.
func (w *WorkingCopy) RestoreLines(ctx context.Context, sel LineSelection) (undo *LineUndo, err error) {
	cached := false
	defer func() {
		if cached {
			pruneAfterSuccess(w.localRepo, err)
		}
	}()
	err = w.editLines(sel.Path, func(f domain.SnapshotFile, current []byte, hash serverDomain.Hash) ([]byte, error) {
		if hash.String() != sel.Hash {
			return nil, changedSinceError(sel.Path)
		}
		if chunker.IsBinary(current) {
			return nil, domain.NewUserError(fmt.Sprintf("%s is not a text file", sel.Path))
		}
		if f.SizeBytes > int64(diff.DefaultBudget.MaxBytes) {
			return nil, tooLargeForLines(sel.Path)
		}
		old, err := w.snapshotContent(ctx, f, &cached)
		if err != nil {
			return nil, err
		}
		next, err := diff.RestoreLines(old, current, sel.OldLines, sel.NewLines, diff.DefaultBudget)
		switch {
		case errors.Is(err, diff.ErrTooLarge):
			return nil, tooLargeForLines(sel.Path)
		case err != nil:
			return nil, domain.NewUserError(err.Error())
		}
		nextHash, _, _, err := chunkFile(f.Path, next, storedEncoding(f.Encoding))
		if err != nil {
			return nil, err
		}
		undo = &LineUndo{Path: sel.Path, Hash: nextHash, Previous: current}
		return next, nil
	})
	if err != nil {
		return nil, err
	}
	return undo, nil
}

// UndoRestoreLines writes back the content a RestoreLines replaced, unless
// the file changed since.
func (w *WorkingCopy) UndoRestoreLines(_ context.Context, undo LineUndo) error {
	return w.editLines(undo.Path, func(_ domain.SnapshotFile, _ []byte, hash serverDomain.Hash) ([]byte, error) {
		if hash != undo.Hash {
			return nil, changedSinceError(undo.Path)
		}
		return undo.Previous, nil
	})
}

// editLines replaces the content of one tracked, unstaged working file with
// what edit returns for it. The file must not change while edit runs.
func (w *WorkingCopy) editLines(path string, edit func(f domain.SnapshotFile, current []byte, hash serverDomain.Hash) ([]byte, error)) error {
	disk, err := cleanBlobPath(path)
	if err != nil {
		return err
	}
	unlock, err := lockShared(w.localRepo)
	if err != nil {
		return err
	}
	defer unlock()
	if err := checkTargetsOutsideBoundaries(w.root, []string{disk}); err != nil {
		return err
	}
	p := serverRel(w.root, disk)
	staged, err := w.listStagedSet()
	if err != nil {
		return err
	}
	if staged[p] {
		return domain.NewUserError(fmt.Sprintf("cannot restore lines of %q with staged changes; unstage it first", disk))
	}
	tracked, _, err := w.restoreSelection([]string{p})
	if err != nil {
		return err
	}
	f, ok := tracked[p]
	if !ok {
		return domain.NewUserError(fmt.Sprintf("%s is not a tracked file", disk))
	}
	if err := checkWriteInsideRoot(w.root, p); err != nil {
		return err
	}
	endWrite, err := beginWorkingWrite(w.localRepo, w.root)
	if err != nil {
		return err
	}
	defer endWrite()

	abs := diskPath(w.root, p)
	before, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return changedSinceError(disk)
	}
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() {
		return domain.NewUserError(fmt.Sprintf("%s is not a file", disk))
	}
	if before.Size() > int64(diff.DefaultBudget.MaxBytes) {
		return tooLargeForLines(disk)
	}
	current, err := os.ReadFile(abs)
	if err != nil {
		return readError(w.root, p, err)
	}
	hash, _, _, err := chunkFile(p, current, storedEncoding(f.Encoding))
	if err != nil {
		return err
	}
	next, err := edit(f, current, hash)
	if err != nil {
		return err
	}
	// An editor may have saved the file while the synced version was loaded.
	after, err := os.Lstat(abs)
	if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return changedSinceError(disk)
	}
	return writeError(w.root, "replace", p, replaceWorkingFile(w.root, disk, materializeTempPrefix, 0, bytes.NewReader(next)))
}

// snapshotContent returns the last synced content of f, fetching what the
// object cache is missing.
func (w *WorkingCopy) snapshotContent(ctx context.Context, f domain.SnapshotFile, cached *bool) ([]byte, error) {
	src := w.pristine()
	src.stored = cached
	if err := src.ensureSnapshotContent(ctx, []domain.SnapshotFile{f}); err != nil {
		return nil, err
	}
	var out []byte
	for _, h := range f.Chunks {
		stored, err := w.loadChunk(h)
		if err != nil {
			return nil, fmt.Errorf("load chunk %s: %w", h, err)
		}
		if out, err = chunker.DecodeAppend(out, f.Encoding, stored); err != nil {
			return nil, fmt.Errorf("decode chunk %s for %s: %w", h, f.Path, err)
		}
	}
	return out, nil
}

func changedSinceError(path string) error {
	return domain.NewConflictError(fmt.Sprintf("%s changed since; nothing was restored", path))
}

func tooLargeForLines(path string) error {
	return domain.NewUserError(fmt.Sprintf("%s is too large to restore by line", path))
}
