package treelisting

import "github.com/nipalab/nipa/internal/domain"

// File returns e as the domain file a reader returns: ID is the content id and
// TreeID the id of the tree whose listing holds e. Chunks and CreatedAt are
// not part of a listing and stay zero.
func (e *Entry) File(treeID int64) *domain.File {
	return &domain.File{
		ID:        e.ID,
		Hash:      e.Hash,
		Name:      e.Name,
		Mode:      e.Mode,
		TreeID:    treeID,
		SizeBytes: e.Size,
		IsBinary:  e.IsBinary,
		Encoding:  e.Encoding,
	}
}

// TreeNode returns e as the domain node of a sub-directory: ID is the child
// tree id. A listing is shared by every path holding the same content, so it
// knows no parent: ParentID stays nil, like CreatedAt and the children.
func (e *Entry) TreeNode() *domain.TreeNode {
	return &domain.TreeNode{
		ID:   e.ID,
		Hash: e.Hash,
		Name: e.Name,
		Mode: e.Mode,
	}
}

// FileEntry is the listing entry of f, with f.ID taken as its content id.
func FileEntry(f *domain.File) Entry {
	return Entry{
		Name:     f.Name,
		Kind:     KindFile,
		Mode:     f.Mode,
		ID:       f.ID,
		Hash:     f.Hash,
		Size:     f.SizeBytes,
		IsBinary: f.IsBinary,
		Encoding: f.Encoding,
	}
}

// DirEntry is the listing entry of the sub-directory n, with n.ID taken as
// its tree id.
func DirEntry(n *domain.TreeNode) Entry {
	return Entry{Name: n.Name, Kind: KindDir, Mode: n.Mode, ID: n.ID, Hash: n.Hash}
}

// ToDomain returns the files and sub-directories of entries as domain values,
// each in listing order, the files carrying treeID (see Entry.File).
func ToDomain(entries []Entry, treeID int64) (files []*domain.File, dirs []*domain.TreeNode) {
	for i := range entries {
		if entries[i].Kind == KindDir {
			dirs = append(dirs, entries[i].TreeNode())
		} else {
			files = append(files, entries[i].File(treeID))
		}
	}
	return files, dirs
}
