package treeconvert

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/nipalab/nipa/ee/repository/postgres"
	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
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

// Verify compares, for every converted commit of the given projects (all
// converted projects when none is given), the tree the old readers returned
// from tree_nodes / files / file_chunks with the tree the repositories return
// now: the same paths, file modes, sizes, binary flags, encodings, hashes and
// chunk lists (hashes and sizes; chunk ids are the project's own now), and
// the same directory modes. It also checks that every new tree's hash is the
// tree hash of what it lists. Every distinct (old directory, new tree) pair is
// compared once, so the cost follows distinct directories, not commits.
func Verify(ctx context.Context, db *sql.DB, projectIDs ...int64) (VerifyReport, error) {
	var report VerifyReport
	q := sqlcPostgres.New(db)
	if len(projectIDs) == 0 {
		rows, err := db.QueryContext(ctx, `SELECT project_id FROM tree_conversion_projects ORDER BY project_id`)
		if err != nil {
			return report, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return report, err
			}
			projectIDs = append(projectIDs, id)
		}
		if err := rows.Close(); err != nil {
			return report, err
		}
	}
	v := &verifier{db: db, q: q, repo: postgres.NewBranchRepository(db), report: &report}
	for _, projectID := range projectIDs {
		report.Projects++
		if err := v.project(ctx, projectID); err != nil {
			return report, fmt.Errorf("treeconvert: verify project %d: %w", projectID, err)
		}
	}
	return report, nil
}

type verifier struct {
	db     *sql.DB
	q      *sqlcPostgres.Queries
	repo   *postgres.BranchRepository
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
	commits, err := v.q.TreeConversionCommits(ctx, projectID)
	if err != nil {
		return err
	}
	seen := map[pairKey]bool{}
	var level []pair
	for _, c := range commits {
		v.report.Commits++
		old, err := v.q.TreeNodeGet(ctx, c.OldTreeID)
		if err != nil {
			return fmt.Errorf("commit %d: old root %d: %w", c.ID, c.OldTreeID, err)
		}
		root, err := v.repo.GetTreeNode(ctx, c.TreeID)
		if err != nil {
			return fmt.Errorf("commit %d: tree %d: %w", c.ID, c.TreeID, err)
		}
		p := pair{oldRef: old.ID, oldHash: hashOf(old.Hash), newID: root.ID, newHash: root.Hash, path: fmt.Sprintf("commit %d:/", c.ID)}
		key := pairKey{p.oldHash, p.newID}
		if !seen[key] {
			seen[key] = true
			level = append(level, p)
		}
	}
	for len(level) > 0 {
		var next []pair
		for start := 0; start < len(level); start += idBatch {
			batch := level[start:min(start+idBatch, len(level))]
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

// oldLevel is what the old readers returned for a batch of ref ids.
type oldLevel struct {
	files    map[int64][]sqlcPostgres.FileListByTreesRow
	children map[int64][]sqlcPostgres.TreeNodeListChildrenByTreesRow
	chunks   map[int64][]sqlcPostgres.ChunkListByContentTreesRow
}

func (v *verifier) readOld(ctx context.Context, refs []int64) (oldLevel, error) {
	out := oldLevel{
		files:    map[int64][]sqlcPostgres.FileListByTreesRow{},
		children: map[int64][]sqlcPostgres.TreeNodeListChildrenByTreesRow{},
		chunks:   map[int64][]sqlcPostgres.ChunkListByContentTreesRow{},
	}
	files, err := v.q.FileListByTrees(ctx, refs)
	if err != nil {
		return out, err
	}
	contentSeen := map[int64]bool{}
	var contentIDs []int64
	for _, f := range files {
		out.files[f.RefID] = append(out.files[f.RefID], f)
		if !contentSeen[f.TreeID.Int64] {
			contentSeen[f.TreeID.Int64] = true
			contentIDs = append(contentIDs, f.TreeID.Int64)
		}
	}
	children, err := v.q.TreeNodeListChildrenByTrees(ctx, refs)
	if err != nil {
		return out, err
	}
	for _, c := range children {
		out.children[c.RefID] = append(out.children[c.RefID], c)
	}
	if len(contentIDs) > 0 {
		chunks, err := v.q.ChunkListByContentTrees(ctx, contentIDs)
		if err != nil {
			return out, err
		}
		for _, c := range chunks {
			out.chunks[c.FileID] = append(out.chunks[c.FileID], c)
		}
	}
	return out, nil
}

// compare compares a batch of pairs and returns their sub-directory pairs.
func (v *verifier) compare(ctx context.Context, batch []pair) ([]pair, error) {
	refs := make([]int64, len(batch))
	newIDs := make([]int64, len(batch))
	for i, p := range batch {
		refs[i] = p.oldRef
		newIDs[i] = p.newID
	}
	old, err := v.readOld(ctx, refs)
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
		oldFiles := old.files[p.oldRef]
		nf := newFiles[p.newID]
		if len(oldFiles) != len(nf) {
			v.report.mismatch("%s: %d files before, %d now", p.path, len(oldFiles), len(nf))
		}
		fileEntries := make([]treehash.FileEntry, 0, len(nf))
		for _, f := range nf {
			fileEntries = append(fileEntries, treehash.FileEntry{Name: f.Name, Mode: f.Mode, Hash: f.Hash})
		}
		// By name, not position: the old reads ordered by the database
		// collation, listings order bytewise.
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
			v.compareFile(p.path, o, old.chunks[o.ID], n)
		}
		oldDirs := old.children[p.oldRef]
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

func (v *verifier) compareFile(dirPath string, o sqlcPostgres.FileListByTreesRow, oldChunks []sqlcPostgres.ChunkListByContentTreesRow, n *domain.File) {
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
