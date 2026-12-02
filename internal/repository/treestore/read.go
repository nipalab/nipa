package treestore

import (
	"fmt"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/treelisting"
)

// RootName and RootMode are what a tree read by id reports: a stored tree
// has no name or mode of its own (its parents' listings hold them), and only
// a commit's root is ever read by id.
const (
	RootName = "root"
	RootMode = 0o444
)

// Row is a stored trees row as a dialect reads it.
type Row struct {
	ID      int64
	Hash    []byte
	Entries []byte
}

// RootNode is the domain node of the tree with the given id and hash read on
// its own (a commit root). ParentID stays nil: a tree is shared by every path
// and parent holding its content.
func RootNode(id int64, hash []byte) *domain.TreeNode {
	return &domain.TreeNode{ID: id, Hash: hashOf(hash), Name: RootName, Mode: RootMode}
}

func hashOf(b []byte) domain.Hash {
	var h domain.Hash
	copy(h[:], b)
	return h
}

// corrupt is the error of a listing that does not decode.
func corrupt(id int64, err error) error {
	e := domain.NewErrorDatabase(fmt.Sprintf("tree %d: %v", id, err))
	e.Cause = err
	return e
}

// FindDir returns the sub-directory name of the stored tree, or a not found
// error when the tree has no such entry or the entry is a file. It decodes at
// most one restart group of the listing (treelisting.Listing.Find).
func FindDir(row Row, name string) (*domain.TreeNode, error) {
	l, err := treelisting.Open(row.Entries)
	if err != nil {
		return nil, corrupt(row.ID, err)
	}
	e, ok, err := l.Find(name)
	if err != nil {
		return nil, corrupt(row.ID, err)
	}
	if !ok || !e.IsDir() {
		return nil, domain.NewErrorRecordNotFound()
	}
	return e.TreeNode(), nil
}

// Level is the decoded content of several trees read together: files and
// sub-directories keyed by tree id, each in name order. Trees without files
// (or without sub-directories) have no entry in that map.
type Level struct {
	Files map[int64][]*domain.File
	Dirs  map[int64][]*domain.TreeNode
	// ContentIDs lists the distinct content ids of all files, in first-seen
	// order.
	ContentIDs []int64
}

// DecodeLevel decodes rows. Files carry the id of the tree that lists them
// as TreeID and their content id as ID; the same content listed under
// several names or trees gets one File value per listing entry.
func DecodeLevel(rows []Row) (Level, error) {
	level := Level{Files: map[int64][]*domain.File{}, Dirs: map[int64][]*domain.TreeNode{}}
	seen := map[int64]struct{}{}
	for _, row := range rows {
		entries, err := treelisting.Decode(row.Entries)
		if err != nil {
			return Level{}, corrupt(row.ID, err)
		}
		files, dirs := treelisting.ToDomain(entries, row.ID)
		if len(files) > 0 {
			level.Files[row.ID] = files
		}
		if len(dirs) > 0 {
			level.Dirs[row.ID] = dirs
		}
		for _, f := range files {
			if _, ok := seen[f.ID]; ok {
				continue
			}
			seen[f.ID] = struct{}{}
			level.ContentIDs = append(level.ContentIDs, f.ID)
		}
	}
	return level, nil
}

// AttachChunks gives every file its own copy of its content's chunk list, so
// two names (or two trees) listing one content never share a slice.
func AttachChunks(files map[int64][]*domain.File, chunks map[int64][]domain.Chunk) {
	for _, list := range files {
		for _, f := range list {
			if c := chunks[f.ID]; len(c) > 0 {
				f.Chunks = append([]domain.Chunk(nil), c...)
			}
		}
	}
}

// Entries returns the entries of the stored tree in name order, files and
// sub-directories together, without chunk lists.
func Entries(row Row) ([]domain.TreeEntry, error) {
	entries, err := treelisting.Decode(row.Entries)
	if err != nil {
		return nil, corrupt(row.ID, err)
	}
	out := make([]domain.TreeEntry, len(entries))
	for i := range entries {
		e := &entries[i]
		out[i] = domain.TreeEntry{
			Name:      e.Name,
			IsDir:     e.IsDir(),
			Mode:      e.Mode,
			ID:        e.ID,
			Hash:      e.Hash,
			SizeBytes: e.Size,
			IsBinary:  e.IsBinary,
			Encoding:  e.Encoding,
		}
	}
	return out, nil
}
