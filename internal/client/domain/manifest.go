package domain

import serverDomain "github.com/nipalab/nipa/internal/domain"

// ManifestSink receives a full recursive manifest entry by entry, in the
// order the server streams it: a directory, then its files, then its
// subdirectories, each the same way (depth first). Paths are relative to the
// root without a leading slash; the root directory's path is "". Every name
// was checked as a safe local path segment and every hash is whole before it
// gets here; a File's Hash covers its chunk list and its chunk sizes are all
// zero unless the server sent one per chunk.
//
// The transport may restart the stream (a refreshed token, a throttled
// call); Restart then says that everything received so far must be dropped.
type ManifestSink interface {
	Restart() error
	Dir(path string, hash serverDomain.Hash) error
	File(path string, file *serverDomain.File) error
}
