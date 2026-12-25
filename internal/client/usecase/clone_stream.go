package usecase

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"

	"go.opentelemetry.io/otel/attribute"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/treedelta"
)

// manifestStreamer is a transport that hands a full manifest over entry by
// entry instead of as an assembled tree.
type manifestStreamer interface {
	StreamTreeManifestTo(ctx context.Context, org, project string, target treedelta.Target, paths []string, sink clientDomain.ManifestSink) ([]byte, error)
}

// streamedTreeSaver is a repository that saves a tree delivered row by row.
type streamedTreeSaver interface {
	SaveSyncedTreeRows(commitID string, sparse []string, view []byte, rows func(dir func(path string, hash domain.Hash) error, file func(path string, f *domain.File) error) error) error
}

// Clone batches: the files of one batch are planned, downloaded and written
// together, so what a clone holds is bounded by these, not by the repository.
// A batch closes at whichever limit it reaches first; a file is never split.
var (
	cloneBatchFiles  = 16384
	cloneBatchChunks = 131072
)

// cloneStreamed is the clone of a transport and repository that can stream:
// the manifest goes to a spool file inside .nipa as it arrives (checked for
// unsafe names and file/folder clashes on the way), the working copy is
// written from the spool batch by batch, and the rows are saved from it at the
// end. The order of what lands is the clone's as before: the config, then the
// working files, then the rows with the synced-tree record, then the commit.
// The manifest is read before anything is written, and a manifest that fails
// leaves no .nipa behind, as when the clone read it before creating one.
func (r *Repo) cloneStreamed(ctx context.Context, streamer manifestStreamer, saver streamedTreeSaver, url, org, project, branch, headCommitID string, head *clientDomain.HeadRef, wr clientDomain.WorkingRoot, paths []string, target string, progress ...DownloadProgress) (err error) {
	_, existed := os.Stat(target)
	if err := r.initClone(target, wr); err != nil {
		return err
	}
	unlock, err := lockShared(r.localRepo)
	if err != nil {
		return err
	}
	defer func() { unlock() }()

	manifestTarget := treedelta.Target{CommitID: headCommitID}
	if headCommitID == "" {
		manifestTarget.Branch = branch
	}
	spool, err := newManifestSpool(filepath.Join(target, nipaDir))
	if err == nil {
		defer spool.close()
		spool.view, err = streamer.StreamTreeManifestTo(ctx, org, project, manifestTarget, paths, spool)
	}
	if err == nil {
		err = spool.finish()
	}
	if err != nil {
		unlock()
		unlock = func() {}
		if spool != nil {
			// Windows cannot remove .nipa while the spool inside is open.
			spool.close()
		}
		r.discardClone(target, existed == nil)
		return err
	}

	reportSkipped(target, spool.skipped, progress)

	if err := r.localRepo.SaveConfig(clientDomain.Config{Url: url, Branch: branch, Sparse: paths, Head: head}); err != nil {
		return err
	}
	scope := clientDomain.ChunkScope{
		Org:       org,
		Project:   project,
		CommitIDs: commitIDs(headCommitID),
		Paths:     paths,
	}
	if err := writeSpooledWorkingCopy(ctx, r.repoInterface, r.localRepo, target, spool, scope, progress...); err != nil {
		return err
	}
	if err := saver.SaveSyncedTreeRows(headCommitID, paths, spool.view, spool.rows); err != nil {
		return err
	}
	if headCommitID != "" {
		return r.localRepo.SaveCommit(headCommitID, "")
	}
	return nil
}

// discardClone removes what a clone created before its manifest failed: the
// .nipa directory, and the target itself when the clone created it and it is
// empty again.
func (r *Repo) discardClone(target string, existed bool) {
	if closer, ok := r.localRepo.(io.Closer); ok {
		_ = closer.Close()
	}
	_ = os.RemoveAll(filepath.Join(target, nipaDir))
	if !existed {
		_ = os.Remove(target)
	}
}

// writeSpooledWorkingCopy writes the spooled tree into an empty working copy,
// one batch of files at a time through the sync plan every sync uses (the
// same guards, direct and cached writes, downloads and fingerprints). Nothing
// is removed: the working copy starts empty. The download progress is one
// run over all batches.
func writeSpooledWorkingCopy(ctx context.Context, client chunkDownloader, lr workingCopyLocalRepo, root string, spool *manifestSpool, scope clientDomain.ChunkScope, progress ...DownloadProgress) (err error) {
	ctx, span := obs.StartSpan(ctx, "nipa.sync",
		attribute.String(obs.AttrOrg, scope.Org),
		attribute.String(obs.AttrProject, scope.Project),
		attribute.Int("nipa.sync.files", spool.files),
		attribute.Int("nipa.sync.chunks", spool.chunks))
	defer func() { obs.FinishSpan(span, err) }()

	endWrite, err := beginWorkingWrite(lr, root)
	if err != nil {
		return err
	}
	defer endWrite()
	pins, err := loadPins(lr)
	if err != nil {
		return err
	}
	var batchProgress []DownloadProgress
	var whole *runProgress
	if len(progress) > 0 && progress[0] != nil {
		whole = &runProgress{inner: progress[0], objects: spool.chunks, bytes: spool.bytes}
		batchProgress = []DownloadProgress{whole}
	}
	// One boundary set for every batch, declared by the cloned tree's
	// .nipaexternals (fetched first), so no batch order lets a file land in
	// a declared external.
	bounds, err := syncBoundaries(ctx, client, lr, root, scope, spool.externals, false)
	if err != nil {
		return err
	}
	batches := 0
	var objects cloneObjects
	err = spool.batches(cloneBatchFiles, cloneBatchChunks, func(batch []materializedFile) error {
		batches++
		plan := newSyncPlan(pins, syncOptions{}, bounds)
		plan.missing = func(want []domain.Hash) ([]domain.Hash, error) {
			return objects.missing(lr, want)
		}
		for _, f := range batch {
			plan.write(f, clientDomain.SnapshotFile{}, false)
		}
		if err := plan.run(ctx, client, lr, root, scope, batchProgress...); err != nil {
			return err
		}
		objects.add(plan.cached)
		return nil
	})
	span.SetAttributes(attribute.Int("nipa.sync.batches", batches))
	if err != nil {
		return err
	}
	whole.end()
	return nil
}

// cloneObjects knows which chunks a clone put in its object cache, which was
// empty when the clone began: the chunks of the files each batch wrote from
// the cache. It keeps 8 bytes a chunk, sorted, so a later batch asks the disk
// only about the chunks whose key it holds, where MissingChunks would stat
// every chunk once the cache's fan-out folders exist.
type cloneObjects struct {
	keys []uint64
}

func chunkKey(h domain.Hash) uint64 { return binary.BigEndian.Uint64(h[:8]) }

func (c *cloneObjects) add(hashes map[domain.Hash]struct{}) {
	if len(hashes) == 0 {
		return
	}
	for h := range hashes {
		c.keys = append(c.keys, chunkKey(h))
	}
	slices.Sort(c.keys)
	c.keys = slices.Compact(c.keys)
}

// missing is MissingChunks for the clone: each wanted chunk once, those
// without a key straight away, the others as the repository answers.
func (c *cloneObjects) missing(lr workingCopyLocalRepo, want []domain.Hash) ([]domain.Hash, error) {
	seen := make(map[domain.Hash]struct{}, len(want))
	var missing, maybe []domain.Hash
	for _, h := range want {
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		if _, found := slices.BinarySearch(c.keys, chunkKey(h)); found {
			maybe = append(maybe, h)
		} else {
			missing = append(missing, h)
		}
	}
	if len(maybe) == 0 {
		return missing, nil
	}
	gone, err := lr.MissingChunks(maybe)
	if err != nil {
		return nil, err
	}
	return append(missing, gone...), nil
}

// runProgress turns the downloads of several batches into one run for the
// caller's DownloadProgress: one start with the whole clone's totals, counts
// that carry over from batch to batch, one end. The object total counts every
// chunk of every file, so chunks shared by files can leave the count below it.
type runProgress struct {
	inner   DownloadProgress
	objects int
	bytes   int64

	started               bool
	baseObjects, objsDone int
	baseBytes, bytesDone  int64
}

func (p *runProgress) DownloadStart(int, int64) {
	if !p.started {
		p.started = true
		p.inner.DownloadStart(p.objects, p.bytes)
	}
	p.baseObjects, p.baseBytes = p.baseObjects+p.objsDone, p.baseBytes+p.bytesDone
	p.objsDone, p.bytesDone = 0, 0
}

func (p *runProgress) DownloadProgress(objects int, bytes int64) {
	p.objsDone, p.bytesDone = objects, bytes
	p.inner.DownloadProgress(p.baseObjects+objects, p.baseBytes+bytes)
}

func (p *runProgress) DownloadEnd() {}

func (p *runProgress) end() {
	if p != nil && p.started {
		p.inner.DownloadEnd()
	}
}

// manifestSpool keeps a streamed manifest in a temp file: one record per
// directory and file in stream order, so the clone can go over it twice (to
// write the working copy, then to save the rows) holding one batch at a time.
// On the way in it checks what the tree builder's guards check on a whole
// tree: no path is both a file and a folder (checkWriteLayout's refusal),
// which the depth-first order lets it check holding only the names of the
// directories that are open.
type manifestSpool struct {
	file *os.File
	name string
	w    *bufio.Writer
	buf  []byte
	view []byte

	files, chunks int
	bytes         int64
	// externals is the root .nipaexternals of the tree, nil when it has
	// none: the sync's boundary is declared by it (syncBoundaries).
	externals *materializedFile

	open    []spoolDir
	clashes []string
	// skipped lists what this machine cannot store (skipUnstorable);
	// skippedDir is the last folder of it, with a trailing slash.
	skipped    []string
	skippedDir string
}

// spoolDir is an open directory of the stream with the names seen in it.
type spoolDir struct {
	path  string
	files map[string]struct{}
	dirs  map[string]struct{}
}

const (
	spoolDirRecord  = 'D'
	spoolFileRecord = 'F'
)

// Flags of a spooled file.
const (
	spoolBinary byte = 1 << 0
	spoolSized  byte = 1 << 1
)

// spoolTempPattern names the spool inside .nipa. Where the platform allows it
// the file is unlinked as soon as it is open, so a killed clone leaves none.
const spoolTempPattern = "clone-manifest-*.tmp"

func newManifestSpool(dir string) (*manifestSpool, error) {
	f, err := os.CreateTemp(dir, spoolTempPattern)
	if err != nil {
		return nil, err
	}
	s := &manifestSpool{file: f, name: f.Name(), w: bufio.NewWriterSize(f, 1<<20)}
	if runtime.GOOS != "windows" && os.Remove(f.Name()) == nil {
		s.name = ""
	}
	return s, nil
}

func (s *manifestSpool) close() {
	_ = s.file.Close()
	if s.name != "" {
		_ = os.Remove(s.name)
	}
}

// Restart drops everything spooled: the transport is reading the manifest
// again from its start.
func (s *manifestSpool) Restart() error {
	s.w.Reset(s.file)
	if _, err := s.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := s.file.Truncate(0); err != nil {
		return err
	}
	s.files, s.chunks, s.bytes = 0, 0, 0
	s.externals = nil
	s.open, s.clashes = nil, nil
	s.skipped, s.skippedDir = nil, ""
	return nil
}

func (s *manifestSpool) Dir(p string, hash domain.Hash) error {
	if s.skipUnstorable(p, true) {
		return nil
	}
	if p != "" {
		parent := parentDir(p)
		for len(s.open) > 0 && s.open[len(s.open)-1].path != parent {
			s.open = s.open[:len(s.open)-1]
		}
		if len(s.open) == 0 {
			return fmt.Errorf("malformed tree manifest: directory %q outside the tree", p)
		}
		top := s.open[len(s.open)-1]
		name := path.Base(p)
		if _, isFile := top.files[name]; isFile {
			s.clashes = append(s.clashes, p)
		}
		top.dirs[name] = struct{}{}
	}
	s.open = append(s.open, spoolDir{path: p, files: map[string]struct{}{}, dirs: map[string]struct{}{}})
	b := append(s.buf[:0], spoolDirRecord)
	b = appendSpoolString(b, p)
	b = append(b, hash[:]...)
	s.buf = b
	_, err := s.w.Write(b)
	return err
}

func (s *manifestSpool) File(p string, f *domain.File) error {
	if s.skipUnstorable(p, false) {
		return nil
	}
	if len(s.open) == 0 {
		return fmt.Errorf("malformed tree manifest: file %q outside the tree", p)
	}
	top := s.open[len(s.open)-1]
	if _, isDir := top.dirs[f.Name]; isDir {
		s.clashes = append(s.clashes, p)
	}
	top.files[f.Name] = struct{}{}
	if p == externals.FileName {
		m := materializedFromTree(p, f)
		s.externals = &m
	}

	sized := len(f.Chunks) > 0
	for i := range f.Chunks {
		if f.Chunks[i].SizeBytes <= 0 {
			sized = false
			break
		}
	}
	var flags byte
	if f.IsBinary {
		flags |= spoolBinary
	}
	if sized {
		flags |= spoolSized
	}
	b := append(s.buf[:0], spoolFileRecord)
	b = appendSpoolString(b, p)
	b = binary.AppendVarint(b, int64(f.Mode))
	b = binary.AppendVarint(b, f.SizeBytes)
	b = append(b, flags)
	b = appendSpoolString(b, f.Encoding)
	b = append(b, f.Hash[:]...)
	b = binary.AppendUvarint(b, uint64(len(f.Chunks)))
	var stored int64
	for i := range f.Chunks {
		b = append(b, f.Chunks[i].Hash[:]...)
		if sized {
			b = binary.AppendUvarint(b, uint64(f.Chunks[i].SizeBytes))
			stored += f.Chunks[i].SizeBytes
		}
	}
	s.buf = b
	if !sized {
		stored = f.SizeBytes
	}
	s.files++
	s.chunks += len(f.Chunks)
	s.bytes += stored
	_, err := s.w.Write(b)
	if cap(s.buf) > 1<<20 {
		s.buf = nil
	}
	return err
}

// finish flushes the spool and refuses a tree that holds a path as both a
// file and a folder, before anything is written.
func (s *manifestSpool) finish() error {
	s.open = nil
	if err := writeLayoutError(s.clashes); err != nil {
		return err
	}
	return s.w.Flush()
}

// spoolRecord is one decoded record: a directory (file nil) or a file.
type spoolRecord struct {
	path     string
	hash     domain.Hash
	file     *materializedFile
	isBinary bool
}

// read calls fn for every record in stream order.
func (s *manifestSpool) read(fn func(rec spoolRecord) error) error {
	if _, err := s.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReaderSize(s.file, 1<<20)
	for {
		kind, err := r.ReadByte()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rec, err := readSpoolRecord(r, kind)
		if err != nil {
			return fmt.Errorf("read the clone's manifest spool: %w", err)
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
}

func readSpoolRecord(r *bufio.Reader, kind byte) (spoolRecord, error) {
	var rec spoolRecord
	p, err := readSpoolString(r)
	if err != nil {
		return rec, err
	}
	rec.path = p
	switch kind {
	case spoolDirRecord:
		_, err = io.ReadFull(r, rec.hash[:])
		return rec, err
	case spoolFileRecord:
	default:
		return rec, fmt.Errorf("unknown record %q", kind)
	}
	mode, err := binary.ReadVarint(r)
	if err != nil {
		return rec, err
	}
	size, err := binary.ReadVarint(r)
	if err != nil {
		return rec, err
	}
	flags, err := r.ReadByte()
	if err != nil {
		return rec, err
	}
	encoding, err := readSpoolString(r)
	if err != nil {
		return rec, err
	}
	f := &materializedFile{Path: p, Mode: int(mode), SizeBytes: size, Encoding: encoding}
	if _, err := io.ReadFull(r, f.FileHash[:]); err != nil {
		return rec, err
	}
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return rec, err
	}
	f.ChunkHashes = make([]domain.Hash, n)
	if flags&spoolSized != 0 {
		f.ChunkSizes = make([]int64, n)
	}
	for i := range f.ChunkHashes {
		if _, err := io.ReadFull(r, f.ChunkHashes[i][:]); err != nil {
			return rec, err
		}
		if f.ChunkSizes != nil {
			v, err := binary.ReadUvarint(r)
			if err != nil {
				return rec, err
			}
			f.ChunkSizes[i] = int64(v)
		}
	}
	rec.file, rec.isBinary = f, flags&spoolBinary != 0
	return rec, nil
}

// batches calls fn with the spooled files, batchFiles files or batchChunks
// chunks at a time (a file bigger than that alone); fn may not keep the slice.
func (s *manifestSpool) batches(batchFiles, batchChunks int, fn func([]materializedFile) error) error {
	batch := make([]materializedFile, 0, min(batchFiles, s.files))
	chunks := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := fn(batch)
		clear(batch)
		batch, chunks = batch[:0], 0
		return err
	}
	err := s.read(func(rec spoolRecord) error {
		if rec.file == nil {
			return nil
		}
		if len(batch) > 0 && (len(batch) >= batchFiles || chunks+len(rec.file.ChunkHashes) > batchChunks) {
			if err := flush(); err != nil {
				return err
			}
		}
		batch = append(batch, *rec.file)
		chunks += len(rec.file.ChunkHashes)
		return nil
	})
	if err != nil {
		return err
	}
	return flush()
}

// rows delivers the spooled tree to a row saver (localrepo.SaveSyncedTreeRows).
func (s *manifestSpool) rows(dir func(p string, hash domain.Hash) error, file func(p string, f *domain.File) error) error {
	return s.read(func(rec spoolRecord) error {
		if rec.file == nil {
			return dir(rec.path, rec.hash)
		}
		f := rec.file
		chunks := make([]domain.Chunk, len(f.ChunkHashes))
		for i, h := range f.ChunkHashes {
			chunks[i].Hash = h
		}
		return file(rec.path, &domain.File{
			Name:      path.Base(rec.path),
			Hash:      f.FileHash,
			Mode:      f.Mode,
			SizeBytes: f.SizeBytes,
			IsBinary:  rec.isBinary,
			Encoding:  f.Encoding,
			Chunks:    chunks,
		})
	})
}

func appendSpoolString(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

// maxSpoolString bounds a decoded string, so a damaged spool cannot ask for
// an absurd allocation.
const maxSpoolString = 1 << 20

func readSpoolString(r *bufio.Reader) (string, error) {
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return "", err
	}
	if n > maxSpoolString {
		return "", fmt.Errorf("string of %d bytes", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return string(b), nil
}
