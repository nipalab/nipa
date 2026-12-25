package usecase

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/nipalab/nipa/internal/client/boundary"
	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// snapshotHeadWalker is a repository that reads the tracked files without
// their chunk lists, a page at a time (localrepo.WalkSnapshotHeads).
type snapshotHeadWalker interface {
	WalkSnapshotHeads(fn func(domain.SnapshotFile) error) error
}

// statCacheWalker is a repository that reads its fingerprints a page at a
// time (localrepo.WalkStatCache).
type statCacheWalker interface {
	WalkStatCache(fn func(path string, entry domain.StatEntry) error) error
}

// statusFile is what status keeps of one tracked file: the snapshot fields it
// compares and the file's fingerprint, never its chunk list.
type statusFile struct {
	path     string
	encoding string
	hash     serverDomain.Hash
	mode     int32

	// The stat cache fingerprint, when cached is set: the stat values it
	// was taken with and whether its hash is the tracked one.
	cached          bool
	cacheHashSame   bool
	present         bool
	size, mtime, at int64
}

// statusIndex holds the tracked files in path order with a lookup by path.
type statusIndex struct {
	files  []statusFile
	byPath map[string]int32
}

// loadStatusIndex reads the tracked files and, unless noCache, their
// fingerprints. A repository that walks its rows is read a page at a time;
// any other is read whole and its chunk lists are dropped.
func loadStatusIndex(lr WorkingCopyRepo, noCache bool) (*statusIndex, error) {
	idx := &statusIndex{}
	add := func(f domain.SnapshotFile) error {
		idx.files = append(idx.files, statusFile{path: f.Path, encoding: f.Encoding, hash: f.Hash, mode: int32(f.Mode)})
		return nil
	}
	if walker, ok := lr.(snapshotHeadWalker); ok {
		if err := walker.WalkSnapshotHeads(add); err != nil {
			return nil, err
		}
	} else {
		snapshot, err := lr.Snapshot()
		if err != nil {
			return nil, err
		}
		for _, f := range snapshot.Files {
			_ = add(f)
		}
	}
	if !sort.SliceIsSorted(idx.files, func(i, j int) bool { return idx.files[i].path < idx.files[j].path }) {
		sort.Slice(idx.files, func(i, j int) bool { return idx.files[i].path < idx.files[j].path })
	}
	idx.byPath = make(map[string]int32, len(idx.files))
	for i := range idx.files {
		idx.byPath[idx.files[i].path] = int32(i)
	}
	if noCache {
		return idx, nil
	}
	attach := func(p string, e domain.StatEntry) error {
		i, ok := idx.byPath[p]
		if !ok {
			return nil
		}
		f := &idx.files[i]
		f.cached, f.cacheHashSame = true, e.Hash == f.hash
		f.size, f.mtime, f.at = e.SizeBytes, e.MtimeNS, e.CachedAt
		return nil
	}
	if walker, ok := lr.(statCacheWalker); ok {
		return idx, walker.WalkStatCache(attach)
	}
	cache, err := lr.LoadStatCache()
	if err != nil {
		return nil, err
	}
	for p, e := range cache {
		_ = attach(p, e)
	}
	return idx, nil
}

func (x *statusIndex) lookup(p string) (*statusFile, bool) {
	i, ok := x.byPath[p]
	if !ok {
		return nil, false
	}
	return &x.files[i], true
}

// holdsBelow reports whether a tracked file lies below the folder dir.
func (x *statusIndex) holdsBelow(dir string) bool {
	return sortedHoldsBelow(len(x.files), func(i int) string { return x.files[i].path }, dir)
}

// sortedHoldsBelow reports whether the n sorted paths at(i) hold one below the
// folder dir.
func sortedHoldsBelow(n int, at func(i int) string, dir string) bool {
	prefix := dir + "/"
	i := sort.Search(n, func(i int) bool { return at(i) >= prefix })
	return i < n && strings.HasPrefix(at(i), prefix)
}

// fresh reports whether the fingerprint still describes info (statMatches).
func (f *statusFile) fresh(info fs.FileInfo) bool {
	mtimeNS := info.ModTime().UnixNano()
	return f.cached && f.size == info.Size() && f.mtime == mtimeNS && mtimeNS < f.at
}

// statusRehash is a tracked file status hashes because no fingerprint vouches
// for it: what it needs of the stat, not the FileInfo.
type statusRehash struct {
	file  int32
	perm  fs.FileMode
	size  int64
	mtime int64
}

// unreadChanged decides for a file that cannot be read because another
// program holds it locked: it is modified unless the fingerprint has its size
// and time and the tracked content. Without a fingerprint nothing says it is
// unchanged, so it counts as modified.
func (f *statusFile) unreadChanged(job statusRehash) bool {
	return !f.cached || f.size != job.size || f.mtime != job.mtime || !f.cacheHashSame ||
		trackedModeFromPerm(job.perm, int(f.mode)) != normalizedMode(int(f.mode))
}

// unreadWarning tells which tracked files status could not read; "" for none.
func unreadWarning(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	sort.Strings(paths)
	shown, more := paths, ""
	if len(shown) > maxListedLocalChanges {
		shown, more = shown[:maxListedLocalChanges], fmt.Sprintf(" and %d more", len(paths)-maxListedLocalChanges)
	}
	return fmt.Sprintf("could not read %s%s: open and locked in another program; listed as modified unless size and time are those of the last check", strings.Join(shown, ", "), more)
}

// statusFlushEntries is how many fingerprints status saves at once.
const statusFlushEntries = 4096

// rehashStatus hashes jobs on the status worker pool and hands each result to
// done on one goroutine as it comes, saving the fingerprints statusFlushEntries
// at a time: nothing holds a result per file. A file gone since the walk is
// reported to done with its error, and so is one another program holds
// locked; any other error stops the pool.
func (w *WorkingCopy) rehashStatus(ctx context.Context, idx *statusIndex, jobs []statusRehash, done func(job statusRehash, hash serverDomain.Hash, err error) (domain.StatEntry, bool)) error {
	if len(jobs) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	hashOne := func(job statusRehash) (serverDomain.Hash, error) {
		f := &idx.files[job.file]
		if w.hashFile != nil {
			return w.hashFile(f.path, f.encoding)
		}
		hash, _, err := hashWorkingLayout(w.root, f.path, f.encoding)
		return hash, err
	}
	type result struct {
		job  statusRehash
		hash serverDomain.Hash
		err  error
	}
	workers := min(statusHashWorkers(), len(jobs))
	feed := make(chan statusRehash)
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range feed {
				hash, err := hashOne(job)
				results <- result{job: job, hash: hash, err: err}
			}
		}()
	}
	go func() {
		defer close(feed)
		for _, job := range jobs {
			select {
			case feed <- job:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		close(results)
	}()

	var firstErr error
	updates := make(map[string]domain.StatEntry, min(len(jobs), statusFlushEntries))
	flush := func() error {
		if len(updates) == 0 {
			return nil
		}
		err := w.localRepo.SaveStatEntries(updates)
		clear(updates)
		return err
	}
	for r := range results {
		if firstErr != nil {
			continue
		}
		entry, keep := done(r.job, r.hash, r.err)
		if r.err != nil && !isMissing(r.err) && !isFileInUse(r.err) {
			firstErr = fmt.Errorf("hash %q: %w", displayPath(w.root, idx.files[r.job.file].path), r.err)
			cancel()
			continue
		}
		if !keep {
			continue
		}
		updates[idx.files[r.job.file].path] = entry
		if len(updates) >= statusFlushEntries {
			if err := flush(); err != nil {
				firstErr = err
				cancel()
			}
		}
	}
	if firstErr != nil {
		return firstErr
	}
	return flush()
}

// statusWalk walks the working copy for status: for every regular file that
// is not ignored (a tracked or staged path never is) and not behind a parent
// boundary (bounds: a declared external or a nested working copy) fn gets its
// server path, in the walk's order (disk order: the same order in the server
// space, since a re-rooted copy only adds one prefix to every path).
func statusWalk(root string, ignores *ignoreState, bounds *boundary.Set, fn func(rel string) error) error {
	wr := workingRootOf(root)
	return bounds.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Name() == nipaDir {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			if ignores.skipDir(relSlash) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || ignores.skipFile(relSlash) {
			return nil
		}
		return fn(wr.ToServer(relSlash))
	})
}
