package usecase

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/ignore"
	"github.com/nipalab/nipa/internal/provenance"
)

const maxProvenanceScanBytes = 512 << 20

// ProvenanceReport counts the provenance records an add or remove touched.
type ProvenanceReport struct {
	Recorded int
	Moved    int
	Deleted  int
	// Generated lists the folders whose newly staged files look like build
	// output or installed dependencies.
	Generated []ignore.Generated
	// Endings is what the staged files' line endings call for a warning
	// about; it is only filled with AddOptions.CheckEndings.
	Endings EndingReport
}

func (r ProvenanceReport) Changed() bool {
	return r.Recorded+r.Moved+r.Deleted > 0
}

func (r ProvenanceReport) String() string {
	return fmt.Sprintf("provenance: recorded %d, moved %d, deleted %d", r.Recorded, r.Moved, r.Deleted)
}

// MaxProvenanceFileBytes caps the .nipaprovenance.yml read from any side.
const MaxProvenanceFileBytes = 16 << 20

// LoadProvenance reads the clone's .nipaprovenance.yml; nil when absent,
// which means the repository has not opted in. A re-rooted working copy
// (nipa clone --root) never has one: the project's file is at the project
// root, outside the working copy, and a file at the working-copy root is
// just a file of the root folder.
func LoadProvenance(root string) (*provenance.File, error) {
	if !workingRootOf(root).IsIdentity() {
		return nil, nil
	}
	file, err := os.Open(filepath.Join(root, provenance.FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxProvenanceFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxProvenanceFileBytes {
		return nil, domain.NewUserError(fmt.Sprintf("%s is larger than %d bytes", provenance.FileName, MaxProvenanceFileBytes))
	}
	f, err := provenance.Parse(data)
	if err != nil {
		return nil, domain.NewUserError(fmt.Sprintf("%s: %v", provenance.FileName, err))
	}
	return f, nil
}

// RefuseRootedProvenance refuses provenance work in a re-rooted working copy
// (nipa clone --root): the project's .nipaprovenance.yml is at the project
// root, outside it. The clone must be open (the local repository records its
// working root), or the folder reads as an ordinary clone.
func RefuseRootedProvenance(root string) error {
	wr := workingRootOf(root)
	if wr.IsIdentity() {
		return nil
	}
	return domain.NewUserError(fmt.Sprintf("provenance is recorded in the project's root %s, outside this re-rooted working copy (root %q)", provenance.FileName, wr.Prefix()+"/")).
		WithHint("record it from a clone of the whole project", "nipa clone <url> <target>")
}

// SaveProvenance writes the provenance file atomically; never in a re-rooted
// working copy, where it would be a file of the root folder.
func SaveProvenance(root string, f *provenance.File) error {
	if err := RefuseRootedProvenance(root); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(root, ".nipa-provenance-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(f.Marshal()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	target := filepath.Join(root, provenance.FileName)
	perm := materializedMode(0)
	if info, err := os.Stat(target); err == nil {
		perm = info.Mode().Perm()
	}
	if err := os.Chmod(name, perm); err != nil {
		return err
	}
	return replaceFile(name, target)
}

// HashWorkingFile returns the provenance content hash of a working file (p
// relative to the working-copy folder).
func HashWorkingFile(root, p string) (string, error) {
	file, err := os.Open(filepath.Join(root, filepath.FromSlash(p)))
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	return provenance.HashContent(file)
}

func provenanceNow() time.Time {
	return time.Now().UTC().Truncate(time.Second)
}

func (w *WorkingCopy) workingFileInfo(p string) (os.FileInfo, bool, error) {
	info, err := os.Stat(diskPath(w.root, p))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return info, true, nil
}

// recordProvenance fills records for the paths about to be staged: records
// of files gone from the working copy follow a new path with the same
// content, new supported files get the metadata they declare, and staged
// deletions drop what is left. Existing records are never overwritten.
// Tracked paths inside a parent boundary (inside) count as gone and are never
// statted: their files belong to the nested working copy.
func (w *WorkingCopy) recordProvenance(scope *trackedScope, paths []string, inside map[string]bool) (ProvenanceReport, bool, error) {
	var rep ProvenanceReport
	f, err := LoadProvenance(w.root)
	if err != nil || f == nil {
		return rep, false, err
	}
	recorded := f.Paths()
	if err := scope.prefetch(recorded); err != nil {
		return rep, false, err
	}
	tracked := scope.files
	orphans := map[string][]string{}
	for _, p := range recorded {
		if _, ok := tracked[p]; !ok {
			continue
		}
		exists := false
		if !inside[p] {
			var err error
			if _, exists, err = w.workingFileInfo(p); err != nil {
				return rep, false, err
			}
		}
		if !exists {
			hash := f.Files[p].ContentHash
			orphans[hash] = append(orphans[hash], p)
		}
	}
	gone := map[string]bool{}
	for _, p := range paths {
		if p == provenance.FileName {
			continue
		}
		if inside[p] {
			gone[p] = true
			continue
		}
		info, exists, err := w.workingFileInfo(p)
		if err != nil {
			return rep, false, err
		}
		if !exists {
			gone[p] = true
			continue
		}
		if f.Get(p) != nil || !info.Mode().IsRegular() || info.Size() > maxProvenanceScanBytes {
			continue
		}
		if len(orphans) == 0 && !provenance.Supported(p) {
			continue
		}
		hash, err := HashWorkingFile(w.root, p)
		if err != nil {
			return rep, false, err
		}
		if from := orphans[hash]; len(from) > 0 {
			f.Move(from[0], p)
			if orphans[hash] = from[1:]; len(orphans[hash]) == 0 {
				delete(orphans, hash)
			}
			rep.Moved++
			continue
		}
		if rec := w.extractRecord(p); rec != nil {
			rec.ContentHash, rec.RecordedAt = hash, provenanceNow()
			if f.Set(p, rec) == nil {
				rep.Recorded++
			}
		}
	}
	for p := range gone {
		if f.Delete(p) {
			rep.Deleted++
		}
	}
	if !rep.Changed() {
		return rep, false, nil
	}
	return rep, true, SaveProvenance(w.root, f)
}

func (w *WorkingCopy) extractRecord(p string) *provenance.Record {
	if !provenance.Supported(p) {
		return nil
	}
	file, err := os.Open(diskPath(w.root, p))
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	rec, ok, err := provenance.Extract(p, file, provenance.Limits{})
	if err != nil || !ok {
		return nil
	}
	return rec
}

// forgetProvenance drops the records of new files that are unstaged again,
// undoing what add recorded. Tracked files keep their records.
func (w *WorkingCopy) forgetProvenance(paths []string) (ProvenanceReport, bool, error) {
	var rep ProvenanceReport
	if slices.Contains(paths, provenance.FileName) {
		return rep, false, nil
	}
	f, err := LoadProvenance(w.root)
	if err != nil || f == nil {
		return rep, false, err
	}
	scope, err := newTrackedScope(w.localRepo)
	if err != nil {
		return rep, false, err
	}
	untracked, err := scope.untracked(paths)
	if err != nil {
		return rep, false, err
	}
	for _, p := range untracked {
		if f.Delete(p) {
			rep.Deleted++
		}
	}
	if !rep.Changed() {
		return rep, false, nil
	}
	return rep, true, SaveProvenance(w.root, f)
}

// SnapshotPathSet returns the paths of the pinned snapshot, relative to the
// working-copy folder. In a sparse or read-filtered clone it holds only the
// materialized set.
func (w *WorkingCopy) SnapshotPathSet() (map[string]bool, error) {
	snapshot, err := w.localRepo.Snapshot()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	wr := workingRootOf(w.root)
	for _, p := range snapshotPaths(snapshot) {
		if d, ok := wr.ToDisk(p); ok {
			out[d] = true
		}
	}
	return out, nil
}

// TrackedPaths lists the tracked and staged files present in the working
// copy, sorted, relative to the working-copy folder.
func (w *WorkingCopy) TrackedPaths() ([]string, error) {
	snapshot, err := w.localRepo.Snapshot()
	if err != nil {
		return nil, err
	}
	staged, err := w.localRepo.ListStaged()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range append(snapshotPaths(snapshot), staged...) {
		if seen[p] {
			continue
		}
		seen[p] = true
		info, exists, err := w.workingFileInfo(p)
		if err != nil {
			return nil, err
		}
		if exists && info.Mode().IsRegular() {
			out = append(out, displayPath(w.root, p))
		}
	}
	sort.Strings(out)
	return out, nil
}

func withProvenanceFile(paths []string) []string {
	if slices.Contains(paths, provenance.FileName) {
		return paths
	}
	paths = append(paths, provenance.FileName)
	sort.Strings(paths)
	return paths
}
