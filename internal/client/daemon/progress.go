package daemon

import (
	"path/filepath"
	"slices"
	"sync"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/usecase"
)

const opEventBuffer = 64

// progressAdapter bridges the usecase progress callbacks onto the OpEvent
// stream. Events are dropped when the buffer is full: progress is coalesced by
// nature and the stream handler drains eagerly, while the terminal event is
// sent by runOp and never travels through this adapter.
type progressAdapter struct {
	ch chan *daemonpb.OpEvent

	mu        sync.Mutex
	dlTotal   [2]int64 // objects, bytes
	upTotal   [2]int64
	externals bool                // the "externals" phase was announced
	skipped   map[string][]string // by working copy root
	endings   usecase.EndingReport
}

func newProgressAdapter() *progressAdapter {
	return &progressAdapter{ch: make(chan *daemonpb.OpEvent, opEventBuffer)}
}

func (p *progressAdapter) events() <-chan *daemonpb.OpEvent {
	return p.ch
}

func (p *progressAdapter) emit(ev *daemonpb.OpEvent) {
	select {
	case p.ch <- ev:
	default:
	}
}

func (p *progressAdapter) DownloadStart(objects int, estimatedBytes int64) {
	p.mu.Lock()
	p.dlTotal = [2]int64{int64(objects), estimatedBytes}
	p.mu.Unlock()
	p.emit(opStartedEvent("download"))
	p.emit(p.downloadProgress(0, 0))
}

func (p *progressAdapter) DownloadProgress(objectsDone int, bytesDone int64) {
	p.emit(p.downloadProgress(int64(objectsDone), bytesDone))
}

func (p *progressAdapter) DownloadEnd() {
	p.mu.Lock()
	total := p.dlTotal
	p.mu.Unlock()
	p.emit(p.downloadProgress(total[0], total[1]))
}

func (p *progressAdapter) UploadStart(objects int, totalBytes int64) {
	p.mu.Lock()
	p.upTotal = [2]int64{int64(objects), totalBytes}
	p.mu.Unlock()
	p.emit(opStartedEvent("upload"))
	p.emit(p.uploadProgress(0, 0))
}

func (p *progressAdapter) UploadProgress(objectsDone int, bytesDone int64) {
	p.emit(p.uploadProgress(int64(objectsDone), bytesDone))
}

func (p *progressAdapter) UploadVerify(objects int) {
	p.emit(opProgressEvent("verify", 0, int64(objects), 0, 0))
}

func (p *progressAdapter) UploadEnd() {
	p.mu.Lock()
	total := p.upTotal
	p.mu.Unlock()
	p.emit(p.uploadProgress(total[0], total[1]))
}

func (p *progressAdapter) downloadProgress(objectsDone, bytesDone int64) *daemonpb.OpEvent {
	p.mu.Lock()
	total := p.dlTotal
	p.mu.Unlock()
	return opProgressEvent("download", objectsDone, total[0], bytesDone, total[1])
}

func (p *progressAdapter) uploadProgress(objectsDone, bytesDone int64) *daemonpb.OpEvent {
	p.mu.Lock()
	total := p.upTotal
	p.mu.Unlock()
	return opProgressEvent("upload", objectsDone, total[0], bytesDone, total[1])
}

// Skipped keeps what a sync left out for the operation's result
// (usecase.SkippedProgress): it must not be dropped like progress.
func (p *progressAdapter) Skipped(root string, paths []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.skipped == nil {
		p.skipped = map[string][]string{}
	}
	p.skipped[root] = paths
}

// LineEndings keeps the warnings about the pushed files for the push's result
// (usecase.EndingProgress), like Skipped.
func (p *progressAdapter) LineEndings(report usecase.EndingReport) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.endings = report
}

func (p *progressAdapter) lineEndings() *daemonpb.LineEndingReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	return endingReportToPB(p.endings)
}

// skippedBelow lists the skipped paths relative to root, those of its
// externals included.
func (p *progressAdapter) skippedBelow(root string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for dir, paths := range p.skipped {
		prefix := ""
		if rel, err := filepath.Rel(root, dir); err == nil && rel != "." {
			prefix = filepath.ToSlash(rel) + "/"
		}
		for _, path := range paths {
			out = append(out, prefix+path)
		}
	}
	slices.Sort(out)
	return out
}

// external reports one external done (usecase.ExternalsSyncOptions.Report).
// The first one announces the "externals" phase. Like progress, the event is
// dropped when the buffer is full: the terminal result lists every external.
func (p *progressAdapter) external(r usecase.ExternalResult) {
	p.mu.Lock()
	first := !p.externals
	p.externals = true
	p.mu.Unlock()
	if first {
		p.emit(opStartedEvent("externals"))
	}
	p.emit(&daemonpb.OpEvent{Event: &daemonpb.OpEvent_External{External: externalResultToPB(r)}})
}
