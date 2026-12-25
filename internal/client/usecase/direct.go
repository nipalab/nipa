package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/nipalab/nipa/internal/chunker"
	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/fsperm"
	"github.com/nipalab/nipa/internal/domain"
)

type pinLister interface {
	ListPins() ([]string, error)
}

func loadPins(lr any) ([]string, error) {
	if l, ok := lr.(pinLister); ok {
		return l.ListPins()
	}
	return nil, nil
}

// directEligible reports whether f can be written straight into its working
// file: raw content the object cache does not keep, with every chunk's offset
// known from the manifest.
func directEligible(f materializedFile, pins []string) bool {
	if cachedInPristine(clientDomain.SnapshotFile{Path: f.Path, Encoding: f.Encoding}, pins) {
		return false
	}
	if len(f.ChunkSizes) != len(f.ChunkHashes) {
		return false
	}
	var total int64
	for _, size := range f.ChunkSizes {
		if size <= 0 {
			return false
		}
		total += size
	}
	return total == f.SizeBytes
}

type directFile struct {
	job materializeJob
	// tmp is the temp file's name inside the plan's work tree.
	tmp       string
	handles   *tempHandles
	remaining atomic.Int64
	done      atomic.Bool
	replaced  atomic.Bool
}

type directTarget struct {
	file   *directFile
	offset int64
	size   int64
}

// directPlan assembles raw files in place: every file gets a preallocated
// temp file next to its target, chunks are written at their offsets as they
// arrive, and finish swaps the files in after the whole sync succeeded. Every
// step goes through the plan's workTree, which cleanup releases.
type directPlan struct {
	root    string
	wt      *workTree
	release sync.Once
	files   []*directFile
	targets map[domain.Hash][]directTarget
	handles *tempHandles

	mu      sync.Mutex
	entries map[string]clientDomain.StatEntry
}

func newDirectPlan(root string, jobs []materializeJob) (*directPlan, error) {
	wt := acquireWorkTree(root)
	p := &directPlan{
		root:    root,
		wt:      wt,
		targets: make(map[domain.Hash][]directTarget),
		handles: newTempHandles(func(name string) (*os.File, error) {
			f, err := wt.openFile(name, os.O_RDWR, 0)
			return f, refuseEscape("write", name, err)
		}),
		entries: make(map[string]clientDomain.StatEntry, len(jobs)),
	}
	for _, job := range jobs {
		tmp, err := createSizedTemp(wt, root, job.file)
		if err != nil {
			p.cleanup()
			return nil, &materializeError{path: job.file.Path, err: err}
		}
		df := &directFile{job: job, tmp: tmp, handles: p.handles}
		df.remaining.Store(int64(len(job.file.ChunkHashes)))
		p.files = append(p.files, df)
		var offset int64
		for i, h := range job.file.ChunkHashes {
			size := job.file.ChunkSizes[i]
			p.targets[h] = append(p.targets[h], directTarget{file: df, offset: offset, size: size})
			offset += size
		}
	}
	for _, df := range p.files {
		if len(df.job.file.ChunkHashes) == 0 {
			if err := p.complete(df); err != nil {
				p.cleanup()
				return nil, err
			}
		}
	}
	return p, nil
}

// createSizedTemp creates f's temp file, preallocated to its size, next to its
// working file in wt and returns its name there.
func createSizedTemp(wt *workTree, root string, f materializedFile) (string, error) {
	if err := checkWriteInsideRoot(root, f.Path); err != nil {
		return "", err
	}
	name, err := diskName(root, f.Path)
	if err != nil {
		return "", err
	}
	d, done, err := wt.dirOf("write", name, true)
	if err != nil {
		return "", err
	}
	defer done()
	tmp, tmpName, err := createTempIn(d, materializeTempPrefix)
	if err != nil {
		return "", err
	}
	err = tmp.Truncate(f.SizeBytes)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = d.Remove(tmpName)
		return "", err
	}
	return filepath.Join(filepath.Dir(name), tmpName), nil
}

func (p *directPlan) wants(h domain.Hash) bool {
	_, ok := p.targets[h]
	return ok
}

// write places one verified chunk at every offset it occupies, through the
// plan's shared temp-file handles.
func (p *directPlan) write(h domain.Hash, data []byte) error {
	if err := p.place(h, data); err != nil {
		return err
	}
	return p.settle(h)
}

// place writes a verified chunk at its offsets without booking it, so it can
// be repeated; settle books it.
func (p *directPlan) place(h domain.Hash, data []byte) error {
	return eachTargetFile(p.targets[h], func(df *directFile, targets []directTarget) error {
		return writeTargets(df, targets, data)
	})
}

// eachTargetFile calls fn once per file with the run of targets it owns.
func eachTargetFile(targets []directTarget, fn func(df *directFile, targets []directTarget) error) error {
	for start := 0; start < len(targets); {
		df := targets[start].file
		end := start + 1
		for end < len(targets) && targets[end].file == df {
			end++
		}
		if err := fn(df, targets[start:end]); err != nil {
			return &materializeError{path: df.job.file.Path, err: err}
		}
		start = end
	}
	return nil
}

func writeTargets(df *directFile, targets []directTarget, data []byte) error {
	out, err := df.handles.acquire(df)
	if err != nil {
		return err
	}
	defer df.handles.release(df)
	for _, t := range targets {
		if int64(len(data)) != t.size {
			return fmt.Errorf("content length mismatch for %s: chunk is %d bytes, want %d", df.job.file.Path, len(data), t.size)
		}
		if _, err := out.WriteAt(data, t.offset); err != nil {
			return err
		}
	}
	return nil
}

// settle books a chunk that is in place at all its offsets, exactly once per
// chunk, and completes the files it was the last missing piece of.
func (p *directPlan) settle(h domain.Hash) error {
	return eachTargetFile(p.targets[h], func(df *directFile, targets []directTarget) error {
		if df.remaining.Add(-int64(len(targets))) == 0 {
			return p.complete(df)
		}
		return nil
	})
}

const streamBufferSize = 256 << 10

var streamBufferPool = sync.Pool{New: func() any {
	buf := make([]byte, streamBufferSize)
	return &buf
}}

// receive copies one chunk from body to the first offset it occupies while
// hashing it, so the content is verified without ever being held in memory,
// then copies it file to file to its other offsets. It books nothing: a
// repeated call after a broken transfer rewrites the same bytes, and nothing
// it wrote is used unless settle follows.
func (p *directPlan) receive(h domain.Hash, body io.Reader) (int64, error) {
	targets := p.targets[h]
	first := targets[0]
	n, err := receiveTarget(first, h, body)
	if err != nil {
		return n, &materializeError{path: first.file.job.file.Path, err: err}
	}
	for _, t := range targets[1:] {
		if err := copyTarget(first, t); err != nil {
			return n, &materializeError{path: t.file.job.file.Path, err: err}
		}
	}
	return n, nil
}

func receiveTarget(t directTarget, h domain.Hash, body io.Reader) (int64, error) {
	out, err := t.file.handles.acquire(t.file)
	if err != nil {
		return 0, err
	}
	defer t.file.handles.release(t.file)
	buf := streamBufferPool.Get().(*[]byte)
	defer streamBufferPool.Put(buf)
	hasher := chunker.NewHasher()
	// Only the chunk's own bytes reach the file: anything past t.size would
	// land in the next chunk's range (or past the end of the file), and a
	// retry that rewrites just t.size bytes would never repair it.
	n, err := io.CopyBuffer(io.MultiWriter(io.NewOffsetWriter(out, t.offset), hasher), io.LimitReader(body, t.size), *buf)
	if err != nil {
		return n, err
	}
	if n == t.size {
		// One byte past the chunk size is enough to report a mismatch; it
		// is read, never written.
		var probe [1]byte
		extra, probeErr := io.ReadFull(body, probe[:])
		n += int64(extra)
		if probeErr != nil && !errors.Is(probeErr, io.EOF) {
			return n, probeErr
		}
	}
	if n != t.size {
		return n, clientDomain.NewCorruptChunkError(h, fmt.Sprintf("content length mismatch for %s: chunk %s does not have %d bytes", t.file.job.file.Path, h, t.size))
	}
	if hasher.Sum() != h {
		return n, clientDomain.NewCorruptChunkError(h, fmt.Sprintf("chunk hash mismatch for %s", h))
	}
	return n, nil
}

// copyTarget repeats a chunk that is already in place at src at dst.
func copyTarget(src, dst directTarget) error {
	if dst.size != src.size {
		return fmt.Errorf("content length mismatch for %s: chunk is %d bytes, want %d", dst.file.job.file.Path, src.size, dst.size)
	}
	in, err := src.file.handles.acquire(src.file)
	if err != nil {
		return err
	}
	defer src.file.handles.release(src.file)
	out, err := dst.file.handles.acquire(dst.file)
	if err != nil {
		return err
	}
	defer dst.file.handles.release(dst.file)
	buf := streamBufferPool.Get().(*[]byte)
	defer streamBufferPool.Put(buf)
	_, err = io.CopyBuffer(io.NewOffsetWriter(out, dst.offset), io.NewSectionReader(in, src.offset, src.size), *buf)
	return err
}

func (p *directPlan) complete(df *directFile) error {
	f := df.job.file
	if err := p.handles.close(df); err != nil {
		return &materializeError{path: f.Path, err: err}
	}
	mode := materializedMode(f.Mode)
	if name, err := diskName(p.root, f.Path); err == nil && df.job.prevMode != 1 && p.wt.isReadOnly(name) {
		mode &^= 0o222
	}
	if err := p.wt.chmod(df.tmp, fsperm.Mask(mode)); err != nil {
		return &materializeError{path: f.Path, err: err}
	}
	df.done.Store(true)
	return nil
}

// copyLocal writes the chunks the object cache already holds.
func (p *directPlan) copyLocal(ctx context.Context, hashes []domain.Hash, load func(domain.Hash) ([]byte, error)) error {
	return runPool(ctx, hashes, func(h domain.Hash) error {
		data, err := load(h)
		if err != nil {
			return fmt.Errorf("load chunk %s: %w", h, err)
		}
		return p.write(h, data)
	})
}

// finish swaps every assembled file in once the whole sync succeeded, so a
// failed download never leaves part of the new tree in the working copy.
func (p *directPlan) finish(ctx context.Context) error {
	p.handles.closeAll()
	for _, df := range p.files {
		if !df.done.Load() {
			return &materializeError{path: df.job.file.Path, err: fmt.Errorf("incomplete download for %s", df.job.file.Path)}
		}
	}
	return runPool(ctx, p.files, func(df *directFile) error {
		f := df.job.file
		name, err := diskName(p.root, f.Path)
		if err == nil {
			err = writeError(p.root, "replace", f.Path, p.wt.replace(df.tmp, name))
		}
		if err != nil {
			return &materializeError{path: f.Path, err: err}
		}
		df.replaced.Store(true)
		if entry, err := statEntryFor(p.root, f.Path, f.FileHash); err == nil {
			p.mu.Lock()
			p.entries[f.Path] = entry
			p.mu.Unlock()
		}
		return nil
	})
}

// cleanup removes the temp files that were not swapped in and releases the
// work tree; it may run more than once.
func (p *directPlan) cleanup() {
	p.handles.closeAll()
	for _, df := range p.files {
		if !df.replaced.Load() {
			_ = p.wt.remove(df.tmp)
		}
	}
	p.release.Do(p.wt.release)
}

// runPool calls fn for every item on a bounded worker pool and stops feeding
// work after the first failure.
func runPool[T any](ctx context.Context, items []T, fn func(T) error) error {
	if len(items) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		once     sync.Once
		firstErr error
	)
	work := make(chan T)
	for range min(len(items), runtime.GOMAXPROCS(0), maxMaterializeWorkers) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range work {
				if err := fn(item); err != nil {
					once.Do(func() {
						firstErr = err
						cancel()
					})
				}
			}
		}()
	}
feed:
	for _, item := range items {
		select {
		case work <- item:
		case <-ctx.Done():
			break feed
		}
	}
	close(work)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}
