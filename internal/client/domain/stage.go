package domain

import (
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

type SnapshotFile struct {
	Path      string
	Hash      serverDomain.Hash
	Mode      int
	IsBinary  bool
	Encoding  string
	SizeBytes int64
	Chunks    []serverDomain.Hash
}

type Snapshot struct {
	TreeHash string
	Files    []SnapshotFile
}

// StatEntry is a validated working-copy fingerprint: the stat values observed
// when Hash was computed. A later stat match means the file still has Hash.
type StatEntry struct {
	SizeBytes int64
	MtimeNS   int64
	Mode      int
	Hash      serverDomain.Hash
	CachedAt  int64
}

type Status struct {
	Branch    string
	Head      *HeadRef
	Staged    []string
	Added     []string
	Deleted   []string
	Modified  []string
	Untracked []string
	Missing   []string
	Conflicts []string
	Resolved  []string
	// Pending names an operation waiting for continue or abort: merge or
	// revert. PendingRemaining counts the revert targets still to apply.
	Pending          string
	PendingRemaining int
	// Warnings are non-fatal remarks about the working copy (a malformed
	// .nipaexternals, whose declared paths are then ignored).
	Warnings []string
	// Root is the project folder a re-rooted working copy shows as its root
	// (nipa clone --root), "" for none; the paths above are relative to it.
	Root string
}
