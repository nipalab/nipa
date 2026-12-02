package treeconvert

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treehash"
)

// maxReported caps the mismatches a report spells out.
const maxReported = 50

// VerifyReport is what Verify compared.
type VerifyReport struct {
	Projects int
	// Commits counts the converted commits checked (commits stored after the
	// conversion have no old root and are not compared).
	Commits int
	// Pairs counts the distinct (old directory, new tree) pairs compared.
	Pairs int
	Files int
	// Rehashed counts the trees whose hash differs from the old node's
	// stored hash (legacy-format hashes); not a mismatch.
	Rehashed int
	// Mismatches counts every difference; Details spells out the first ones.
	Mismatches int
	Details    []string
}

// OK reports whether nothing differed.
func (r VerifyReport) OK() bool { return r.Mismatches == 0 }

func (r *VerifyReport) mismatch(format string, args ...any) {
	r.Mismatches++
	if len(r.Details) < maxReported {
		r.Details = append(r.Details, fmt.Sprintf(format, args...))
	}
}

// ConvertedCommit is a converted commit: its trees root and the tree_nodes
// root it had.
type ConvertedCommit struct {
	ID        int64
	TreeID    int64
	OldTreeID int64
}

// OldFile is a file as the old readers returned it.
type OldFile struct {
	ID        int64
	Name      string
	Mode      int64
	Hash      []byte
	SizeBytes int64
	IsBinary  bool
	Encoding  string
}

// OldDir is a sub-directory row as the old readers returned it.
type OldDir struct {
	ID   int64
	Name string
	Mode int64
	Hash []byte
}

// OldChunk is a chunk of an old file.
type OldChunk struct {
	Hash      []byte
	SizeBytes int64
}

// OldLevel is what the old readers returned for a batch of tree_nodes ids:
// files and sub-directories by requested id, chunks by file id (in chunk
// index order).
type OldLevel struct {
	Files    map[int64][]OldFile
	Children map[int64][]OldDir
	Chunks   map[int64][]OldChunk
}

// OldTrees reads the old tables the way the readers before the conversion
// did, plus the conversion's record of converted commits.
type OldTrees interface {
	// ConvertedProjects lists the converted projects by id.
	ConvertedProjects(ctx context.Context) ([]int64, error)
	// ConvertedCommits lists a project's converted commits by id.
	ConvertedCommits(ctx context.Context, projectID int64) ([]ConvertedCommit, error)
	// OldRootHashes reads the stored hashes of tree_nodes rows; an id
	// without a row has no entry.
	OldRootHashes(ctx context.Context, ids []int64) (map[int64][]byte, error)
	// ReadOld runs the old batched readers for the ids.
	ReadOld(ctx context.Context, ids []int64) (OldLevel, error)
}

// NewTrees reads the converted trees: the branch repository.
type NewTrees interface {
	GetTreeNode(ctx context.Context, id int64) (*domain.TreeNode, error)
	ListFilesByTrees(ctx context.Context, treeIDs []int64) (map[int64][]*domain.File, error)
	ListTreeChildrenByTrees(ctx context.Context, parentIDs []int64) (map[int64][]*domain.TreeNode, error)
}

// Verify compares, for every converted commit of the given projects (all
// converted projects when none is given), the tree the old readers returned
// from tree_nodes / files / file_chunks with the tree the repository returns
// now: the same paths, file modes, sizes, binary flags, encodings, hashes and
// chunk lists (hashes and sizes; chunk ids are the project's own now), and
// the same directory modes. It also checks that every new tree's hash is the
// tree hash of what it lists. Every distinct (old directory, new tree) pair is
// compared once, so the cost follows distinct directories, not commits.
func Verify(ctx context.Context, old OldTrees, repo NewTrees, projectIDs ...int64) (VerifyReport, error) {
	var report VerifyReport
	if len(projectIDs) == 0 {
		ids, err := old.ConvertedProjects(ctx)
		if err != nil {
			return report, err
		}
		projectIDs = ids
	}
	v := &verifier{old: old, repo: repo, report: &report}
	for _, projectID := range projectIDs {
		report.Projects++
		if err := v.project(ctx, projectID); err != nil {
			return report, fmt.Errorf("treeconvert: verify project %d: %w", projectID, err)
		}
	}
	return report, nil
}

type verifier struct {
	old    OldTrees
	repo   NewTrees
	report *VerifyReport
}

// pair is an old directory (a tree_nodes row, resolved by hash like the old
// readers did) and the new tree it must equal.
type pair struct {
	oldRef  int64
	oldHash domain.Hash
	newID   int64
	newHash domain.Hash
	path    string
}

type pairKey struct {
	oldHash domain.Hash
	newID   int64
}

func (v *verifier) project(ctx context.Context, projectID int64) error {
	commits, err := v.old.ConvertedCommits(ctx, projectID)
	if err != nil {
		return err
	}
	// The roots are read once per distinct root, in batches, not once per
	// commit: commits outnumber distinct roots by far.
	oldHashes := map[int64][]byte{}
	var pendingOld []int64
	for _, c := range commits {
		if _, ok := oldHashes[c.OldTreeID]; !ok {
			oldHashes[c.OldTreeID] = nil
			pendingOld = append(pendingOld, c.OldTreeID)
		}
	}
	for start := 0; start < len(pendingOld); start += IDBatch {
		got, err := v.old.OldRootHashes(ctx, pendingOld[start:min(start+IDBatch, len(pendingOld))])
		if err != nil {
			return err
		}
		for id, h := range got {
			oldHashes[id] = h
		}
	}
	newRoots := map[int64]*domain.TreeNode{}
	seen := map[pairKey]bool{}
	var level []pair
	for _, c := range commits {
		v.report.Commits++
		oldHash := oldHashes[c.OldTreeID]
		if oldHash == nil {
			return fmt.Errorf("commit %d: old root %d does not exist", c.ID, c.OldTreeID)
		}
		root, ok := newRoots[c.TreeID]
		if !ok {
			if root, err = v.repo.GetTreeNode(ctx, c.TreeID); err != nil {
				return fmt.Errorf("commit %d: tree %d: %w", c.ID, c.TreeID, err)
			}
			newRoots[c.TreeID] = root
		}
		p := pair{oldRef: c.OldTreeID, oldHash: hashOf(oldHash), newID: root.ID, newHash: root.Hash, path: fmt.Sprintf("commit %d:/", c.ID)}
		key := pairKey{p.oldHash, p.newID}
		if !seen[key] {
			seen[key] = true
			level = append(level, p)
		}
	}
	for len(level) > 0 {
		var next []pair
		for start := 0; start < len(level); start += IDBatch {
			batch := level[start:min(start+IDBatch, len(level))]
			children, err := v.compare(ctx, batch)
			if err != nil {
				return err
			}
			for _, c := range children {
				key := pairKey{c.oldHash, c.newID}
				if !seen[key] {
					seen[key] = true
					next = append(next, c)
				}
			}
		}
		level = next
	}
	return nil
}

// compare compares a batch of pairs and returns their sub-directory pairs.
func (v *verifier) compare(ctx context.Context, batch []pair) ([]pair, error) {
	refs := make([]int64, len(batch))
	newIDs := make([]int64, len(batch))
	for i, p := range batch {
		refs[i] = p.oldRef
		newIDs[i] = p.newID
	}
	old, err := v.old.ReadOld(ctx, refs)
	if err != nil {
		return nil, err
	}
	newFiles, err := v.repo.ListFilesByTrees(ctx, newIDs)
	if err != nil {
		return nil, err
	}
	newDirs, err := v.repo.ListTreeChildrenByTrees(ctx, newIDs)
	if err != nil {
		return nil, err
	}
	var children []pair
	for _, p := range batch {
		v.report.Pairs++
		if p.oldHash != p.newHash {
			v.report.Rehashed++
		}
		oldFiles := old.Files[p.oldRef]
		nf := newFiles[p.newID]
		if len(oldFiles) != len(nf) {
			v.report.mismatch("%s: %d files before, %d now", p.path, len(oldFiles), len(nf))
		}
		fileEntries := make([]treehash.FileEntry, 0, len(nf))
		for _, f := range nf {
			fileEntries = append(fileEntries, treehash.FileEntry{Name: f.Name, Mode: f.Mode, Hash: f.Hash})
		}
		// By name, not position: the old postgres reads ordered by the
		// database collation, listings order bytewise.
		newByName := make(map[string]*domain.File, len(nf))
		for _, f := range nf {
			newByName[f.Name] = f
		}
		for _, o := range oldFiles {
			n, ok := newByName[o.Name]
			if !ok {
				v.report.mismatch("%s%s: file is gone", p.path, o.Name)
				continue
			}
			v.report.Files++
			v.compareFile(p.path, o, old.Chunks[o.ID], n)
		}
		oldDirs := old.Children[p.oldRef]
		nd := newDirs[p.newID]
		if len(oldDirs) != len(nd) {
			v.report.mismatch("%s: %d folders before, %d now", p.path, len(oldDirs), len(nd))
		}
		treeEntries := make([]treehash.TreeEntry, 0, len(nd))
		for _, d := range nd {
			treeEntries = append(treeEntries, treehash.TreeEntry{Name: d.Name, Hash: d.Hash})
		}
		dirByName := make(map[string]*domain.TreeNode, len(nd))
		for _, d := range nd {
			dirByName[d.Name] = d
		}
		for _, o := range oldDirs {
			n, ok := dirByName[o.Name]
			if !ok {
				v.report.mismatch("%s%s/: folder is gone", p.path, o.Name)
				continue
			}
			if int(o.Mode) != n.Mode {
				v.report.mismatch("%s%s/: mode %o before, %o now", p.path, o.Name, o.Mode, n.Mode)
			}
			children = append(children, pair{
				oldRef:  o.ID,
				oldHash: hashOf(o.Hash),
				newID:   n.ID,
				newHash: n.Hash,
				path:    p.path + n.Name + "/",
			})
		}
		if got := treehash.TreeHash(fileEntries, treeEntries); got != p.newHash {
			v.report.mismatch("%s: tree %d is stored as %s but lists content hashing to %s", p.path, p.newID, p.newHash, got)
		}
	}
	return children, nil
}

func (v *verifier) compareFile(dirPath string, o OldFile, oldChunks []OldChunk, n *domain.File) {
	path := dirPath + o.Name
	switch {
	case hashOf(o.Hash) != n.Hash:
		v.report.mismatch("%s: hash %x before, %s now", path, o.Hash, n.Hash)
	case int(o.Mode) != n.Mode:
		v.report.mismatch("%s: mode %o before, %o now", path, o.Mode, n.Mode)
	case o.SizeBytes != n.SizeBytes:
		v.report.mismatch("%s: size %d before, %d now", path, o.SizeBytes, n.SizeBytes)
	case o.IsBinary != n.IsBinary:
		v.report.mismatch("%s: binary %v before, %v now", path, o.IsBinary, n.IsBinary)
	case o.Encoding != n.Encoding:
		v.report.mismatch("%s: encoding %q before, %q now", path, o.Encoding, n.Encoding)
	}
	if len(oldChunks) != len(n.Chunks) {
		v.report.mismatch("%s: %d chunks before, %d now", path, len(oldChunks), len(n.Chunks))
		return
	}
	for i, c := range oldChunks {
		if hashOf(c.Hash) != n.Chunks[i].Hash || c.SizeBytes != n.Chunks[i].SizeBytes {
			v.report.mismatch("%s: chunk %d is %x (%d bytes) before, %s (%d bytes) now", path, i, c.Hash, c.SizeBytes, n.Chunks[i].Hash, n.Chunks[i].SizeBytes)
			return
		}
	}
}

// hashOf copies a stored hash; a malformed one compares unequal instead of
// panicking.
func hashOf(b []byte) domain.Hash {
	var h domain.Hash
	copy(h[:], b)
	return h
}

// Err is nil when nothing differed, else an error naming the count and the
// first differences.
func (r VerifyReport) Err() error {
	if r.OK() {
		return nil
	}
	const shown = 5
	details := r.Details
	if len(details) > shown {
		details = details[:shown]
	}
	return fmt.Errorf("tree verification found %d mismatches (first: %s)", r.Mismatches, strings.Join(details, "; "))
}

// Gate is the step between the tree listings migration and the one that
// drops the old tables (internal/treeupgrade): it converts, then verifies
// every converted commit, and fails unless the verifier found nothing. The
// drop is irreversible, so a clean verifier pass is what allows it.
func Gate(ctx context.Context, log *slog.Logger, convert func(context.Context) error, verify func(context.Context) (VerifyReport, error)) error {
	if log == nil {
		log = slog.Default()
	}
	if err := convert(ctx); err != nil {
		return err
	}
	started := time.Now()
	report, err := verify(ctx)
	if err != nil {
		return fmt.Errorf("treeconvert: verify: %w", err)
	}
	log.Info("tree conversion: verified", "projects", report.Projects, "commits", report.Commits,
		"directories", report.Pairs, "files", report.Files, "rehashed", report.Rehashed,
		"mismatches", report.Mismatches, "duration", time.Since(started).Round(time.Millisecond))
	for _, d := range report.Details {
		log.Error("tree conversion: mismatch", "detail", d)
	}
	return report.Err()
}
