package usecase

import (
	"context"
	"io"
	"os"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/diff"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// maxEndingExamples is how many paths a line ending warning names.
const maxEndingExamples = 3

// Budget of the line ending check of add, the only reason add reads file
// contents. A larger add is checked up to it, changed files first; push sees
// every file anyway, as it reads them all.
var (
	maxAddEndingFiles       = 1000
	maxAddEndingBytes int64 = 64 << 20
)

// EndingFiles counts the files a warning is about and names the first ones.
type EndingFiles struct {
	Count    int
	Examples []string
}

func (f *EndingFiles) add(path string) {
	f.Count++
	if len(f.Examples) < maxEndingExamples {
		f.Examples = append(f.Examples, path)
	}
}

// EndingReport lists the text files whose line endings look like an accident.
// Files are stored byte for byte either way.
type EndingReport struct {
	// Mixed files hold both LF and CRLF endings and their base version, if
	// any, did not.
	Mixed EndingFiles
	// ToCRLF and ToLF files had only the other ending in their base version.
	ToCRLF EndingFiles
	ToLF   EndingFiles
}

// Empty reports whether there is nothing to warn about.
func (r EndingReport) Empty() bool {
	return r.Mixed.Count+r.ToCRLF.Count+r.ToLF.Count == 0
}

func (r *EndingReport) add(issue endingIssue, path string) {
	switch issue {
	case endingMixed:
		r.Mixed.add(path)
	case endingToCRLF:
		r.ToCRLF.add(path)
	case endingToLF:
		r.ToLF.add(path)
	}
}

// EndingProgress is implemented by upload progress sinks that want to warn
// about the line endings of the pushed files. It is called at most once, after
// the upload, and only with something to report.
type EndingProgress interface {
	LineEndings(report EndingReport)
}

type endingIssue uint8

const (
	endingOK endingIssue = iota
	endingMixed
	endingToCRLF
	endingToLF
)

// endingIssueOf judges a text file of the given style. base is the tracked
// version it replaces, nil for a new file, and only read when the answer
// depends on it. A base that is not cached gives no warning: nothing is
// downloaded to find out.
func endingIssueOf(style diff.EndingStyle, base *domain.SnapshotFile, chunks chunkOpener) endingIssue {
	if style == diff.EndingsNone || (base == nil && style != diff.EndingsMixed) {
		return endingOK
	}
	was := diff.EndingsNone
	if base != nil && !base.IsBinary {
		var ok bool
		if was, ok = cachedEndings(*base, style, chunks); !ok {
			return endingOK
		}
	}
	switch {
	case style == diff.EndingsMixed && was != diff.EndingsMixed:
		return endingMixed
	case style == diff.EndingsCRLF && was == diff.EndingsLF:
		return endingToCRLF
	case style == diff.EndingsLF && was == diff.EndingsCRLF:
		return endingToLF
	default:
		return endingOK
	}
}

// chunkOpener reads the local object cache.
type chunkOpener interface {
	OpenChunk(hash serverDomain.Hash) (io.ReadCloser, error)
}

// cachedEndings returns the line ending style of a tracked version from the
// object cache, one chunk in memory at a time; ok is false when a chunk it
// needs is not there. It stops at the first chunk that rules a warning about a
// file now of style now out: the version was mixed, or had that ending too.
func cachedEndings(f domain.SnapshotFile, now diff.EndingStyle, chunks chunkOpener) (style diff.EndingStyle, ok bool) {
	if chunks == nil {
		return diff.EndingsNone, false
	}
	var scan diff.EndingScanner
	for _, hash := range f.Chunks {
		data, err := readCachedChunk(chunks, hash)
		if err != nil {
			return diff.EndingsNone, false
		}
		if data, err = chunker.Decode(storedEncoding(f.Encoding), data); err != nil {
			return diff.EndingsNone, false
		}
		_, _ = scan.Write(data)
		if s := scan.Style(); s == diff.EndingsMixed || s == now {
			return s, true
		}
	}
	return scan.Style(), true
}

func readCachedChunk(chunks chunkOpener, hash serverDomain.Hash) ([]byte, error) {
	rc, err := chunks.OpenChunk(hash)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(rc)
}

// endingReader notes the line endings of the content read through it.
type endingReader struct {
	io.ReadSeeker
	scan diff.EndingScanner
}

func (r *endingReader) Read(p []byte) (int, error) {
	n, err := r.ReadSeeker.Read(p)
	_, _ = r.scan.Write(p[:n])
	return n, err
}

// Seek starts over: the chunker rewinds a large text to read it again.
func (r *endingReader) Seek(offset int64, whence int) (int64, error) {
	r.scan = diff.EndingScanner{}
	return r.ReadSeeker.Seek(offset, whence)
}

// endingWatch collects the line ending issues of a push, one byte per file.
// saw may be called concurrently for different files.
type endingWatch struct {
	chunks     chunkOpener
	baseByPath map[string]domain.SnapshotFile
	issues     []endingIssue
}

func newEndingWatch(repo any, baseByPath map[string]domain.SnapshotFile, files int) *endingWatch {
	chunks, _ := repo.(chunkOpener)
	return &endingWatch{chunks: chunks, baseByPath: baseByPath, issues: make([]endingIssue, files)}
}

// saw judges the staged file at idx, which was read as file.
func (w *endingWatch) saw(idx int, file *serverDomain.PushFile, style diff.EndingStyle) {
	base, tracked := w.baseByPath[file.Path]
	switch {
	case !tracked:
		w.issues[idx] = endingIssueOf(style, nil, w.chunks)
	case base.Hash != file.FileHash:
		w.issues[idx] = endingIssueOf(style, &base, w.chunks)
	}
}

func (w *endingWatch) report(root string, staged []stagedFile) EndingReport {
	var out EndingReport
	for i, issue := range w.issues {
		if issue != endingOK {
			out.add(issue, displayPath(root, staged[i].path))
		}
	}
	return out
}

// checkEndings reads the staged text files among paths, up to the budget of
// add, and reports their line endings. gone holds the paths staged as
// deletions. It is best effort: a file it cannot read is left to push.
func (w *WorkingCopy) checkEndings(ctx context.Context, tracked map[string]domain.SnapshotFile, paths []string, gone map[string]bool) EndingReport {
	var out EndingReport
	files, total := 0, int64(0)
	for _, wantTracked := range []bool{true, false} {
		for _, p := range paths {
			base, isTracked := tracked[p]
			if isTracked != wantTracked || gone[p] {
				continue
			}
			if files == maxAddEndingFiles || ctx.Err() != nil {
				return out
			}
			info, err := os.Stat(diskPath(w.root, p))
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			files++
			if info.Size() > maxAddEndingBytes-total {
				continue
			}
			style, read := fileEndings(diskPath(w.root, p))
			total += read
			var from *domain.SnapshotFile
			if isTracked {
				from = &base
			}
			if issue := endingIssueOf(style, from, w.localRepo); issue != endingOK {
				out.add(issue, displayPath(w.root, p))
			}
		}
	}
	return out
}

// fileEndings returns the line ending style of the file at abs, none for a
// binary or unreadable one, and how much of it was read. It stops once the
// file is known to be mixed.
func fileEndings(abs string) (diff.EndingStyle, int64) {
	f, err := os.Open(abs)
	if err != nil {
		return diff.EndingsNone, 0
	}
	defer func() { _ = f.Close() }()
	if isBinary, err := chunker.ProbeBinary(f); err != nil || isBinary {
		return diff.EndingsNone, 0
	}
	var scan diff.EndingScanner
	var read int64
	buf := make([]byte, 64<<10)
	for {
		n, err := f.Read(buf)
		read += int64(n)
		_, _ = scan.Write(buf[:n])
		switch {
		case err == io.EOF || scan.Style() == diff.EndingsMixed:
			return scan.Style(), read
		case err != nil:
			return diff.EndingsNone, read
		}
	}
}
