package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/preview"
)

// maxUntrackedText bounds how much of a new, untracked text file is turned
// into a diff; larger files only get metadata, like the daemon's hunk budget.
const maxUntrackedText = 1 << 20

type FileChange struct {
	Path   string `json:"path"`
	Status string `json:"status"` // added, modified, deleted, untracked
	Kind   string `json:"kind"`
}

type Changes struct {
	Branch   string `json:"branch"`
	Detached string `json:"detached,omitempty"` // tag name or commit id while HEAD is detached
	// DetachedKind is tag or commit while HEAD is detached.
	DetachedKind string       `json:"detachedKind,omitempty"`
	Staged       []FileChange `json:"staged"`
	Unstaged     []FileChange `json:"unstaged"`
	Conflicts    []string     `json:"conflicts"`
	Resolved     []string     `json:"resolved"`
	// Pending is merge or revert while one waits for continue or abort.
	Pending          string `json:"pending,omitempty"`
	PendingRemaining int    `json:"pendingRemaining,omitempty"`
	// Externals lists the externals that are not ok (local metadata only).
	Externals []External `json:"externals,omitempty"`
	// LineEndings warns about the files just staged; only Stage sets it.
	LineEndings *LineEndingReport `json:"lineEndings,omitempty"`
}

// LineEndingReport lists the text files whose line endings look like an
// accident. A kind without files is unset.
type LineEndingReport struct {
	// Mixed files hold both LF and CRLF endings, unlike their last version.
	Mixed  *LineEndingFiles `json:"mixed,omitempty"`
	ToCRLF *LineEndingFiles `json:"toCrlf,omitempty"`
	ToLF   *LineEndingFiles `json:"toLf,omitempty"`
}

// LineEndingFiles counts files and names the first ones (3 at most).
type LineEndingFiles struct {
	Count    int      `json:"count"`
	Examples []string `json:"examples"`
}

func toLineEndings(r *daemonpb.LineEndingReport) *LineEndingReport {
	files := func(f *daemonpb.LineEndingFiles) *LineEndingFiles {
		if f.GetCount() == 0 {
			return nil
		}
		return &LineEndingFiles{Count: int(f.GetCount()), Examples: append([]string{}, f.GetExamples()...)}
	}
	out := LineEndingReport{Mixed: files(r.GetMixed()), ToCRLF: files(r.GetToCrlf()), ToLF: files(r.GetToLf())}
	if out == (LineEndingReport{}) {
		return nil
	}
	return &out
}

type FileSide struct {
	Path   string `json:"path"`
	Mode   int    `json:"mode"`
	Size   int64  `json:"size"`
	Binary bool   `json:"binary"`
	Hash   string `json:"hash"`
}

type DiffLine struct {
	Kind      string `json:"kind"` // context, added, removed
	Old       int64  `json:"old"`  // 0 when the line only exists on the new side
	New       int64  `json:"new"`  // 0 when the line only exists on the old side
	Text      string `json:"text"`
	NoNewline bool   `json:"noNewline,omitempty"`
}

type DiffHunk struct {
	OldStart int64      `json:"oldStart"`
	OldLines int64      `json:"oldLines"`
	NewStart int64      `json:"newStart"`
	NewLines int64      `json:"newLines"`
	Lines    []DiffLine `json:"lines"`
}

type FileDiff struct {
	Path         string     `json:"path"`
	OldPath      string     `json:"oldPath,omitempty"`
	Status       string     `json:"status"` // added, modified, deleted, renamed
	Kind         string     `json:"kind"`
	Similarity   int        `json:"similarity,omitempty"`
	Old          *FileSide  `json:"old"`
	New          *FileSide  `json:"new"`
	Additions    int64      `json:"additions"`
	Deletions    int64      `json:"deletions"`
	Hunks        []DiffHunk `json:"hunks"`
	HunksOmitted bool       `json:"hunksOmitted,omitempty"`
	// CountsApproximate marks Additions/Deletions as an upper-bound estimate
	// for a file too big to diff.
	CountsApproximate  bool `json:"countsApproximate,omitempty"`
	ContentUnavailable bool `json:"contentUnavailable,omitempty"`
	Untracked          bool `json:"untracked,omitempty"`
	// LineEndings is set when only the line endings changed, for example
	// "LF -> CRLF" or "still mixed LF/CRLF".
	LineEndings string `json:"lineEndings,omitempty"`
	// OldRevision and NewRevision are set for a commit's changes; the working
	// copy diff leaves them empty.
	OldRevision string `json:"oldRevision,omitempty"`
	NewRevision string `json:"newRevision,omitempty"`
	// OldSource and NewSource name a blob source other than revision for
	// the sides (shelf_base and shelf, with the shelf id as revision).
	OldSource string `json:"oldSource,omitempty"`
	NewSource string `json:"newSource,omitempty"`
}

// Changes returns the working-copy status of a clone, grouped the way the
// Changes screen shows it.
func (s *Service) Changes(ctx context.Context, root string) (Changes, error) {
	return s.statusCall(ctx, root, func(c daemonpb.NipaDaemonClient) (*daemonpb.StatusResponse, error) {
		return c.Status(ctx, &daemonpb.StatusRequest{Root: root})
	})
}

// Stage adds files (including deletions) to the next push.
func (s *Service) Stage(ctx context.Context, root string, paths []string) (Changes, error) {
	return s.statusCall(ctx, root, func(c daemonpb.NipaDaemonClient) (*daemonpb.StatusResponse, error) {
		return c.Stage(ctx, &daemonpb.StageRequest{Root: root, Add: paths, CheckLineEndings: true})
	})
}

// Unstage drops files from the next push; their edits stay on disk.
func (s *Service) Unstage(ctx context.Context, root string, paths []string) (Changes, error) {
	return s.statusCall(ctx, root, func(c daemonpb.NipaDaemonClient) (*daemonpb.StatusResponse, error) {
		return c.Stage(ctx, &daemonpb.StageRequest{Root: root, Unstage: paths})
	})
}

// Discard restores tracked files to the last synced version.
func (s *Service) Discard(ctx context.Context, root string, paths []string) (Changes, error) {
	return s.statusCall(ctx, root, func(c daemonpb.NipaDaemonClient) (*daemonpb.StatusResponse, error) {
		return c.Restore(ctx, &daemonpb.RestoreRequest{Root: root, Paths: paths})
	})
}

// LineSelection names changed lines of one file's FileDiff. Hash is the new
// side's hash, so lines of a file that changed since are refused.
type LineSelection struct {
	Path     string  `json:"path"`
	Hash     string  `json:"hash"`
	OldLines []int32 `json:"oldLines"` // removed lines to bring back
	NewLines []int32 `json:"newLines"` // added lines to drop
}

// PropertySelection names one property of an object in a file's SceneCompare;
// Hash is as in LineSelection.
type PropertySelection struct {
	Path     string `json:"path"`
	Hash     string `json:"hash"`
	Object   string `json:"object"`
	Property string `json:"property"`
}

// LinesDiscarded is the outcome of DiscardLines and DiscardProperty; UndoID
// goes to UndoDiscardLines.
type LinesDiscarded struct {
	Changes Changes `json:"changes"`
	UndoID  string  `json:"undoId"`
}

// DiscardLines discards the selected changed lines of one file and keeps its
// other changes.
func (s *Service) DiscardLines(ctx context.Context, root string, sel LineSelection) (LinesDiscarded, error) {
	return s.discardPart(ctx, root, func(c daemonpb.NipaDaemonClient) (*daemonpb.RestoreLinesResponse, error) {
		return c.RestoreLines(ctx, &daemonpb.RestoreLinesRequest{Root: root, Path: sel.Path, Hash: sel.Hash, OldLines: sel.OldLines, NewLines: sel.NewLines})
	})
}

// DiscardProperty puts one property of a scene object back to its last synced
// value and keeps the file's other changes.
func (s *Service) DiscardProperty(ctx context.Context, root string, sel PropertySelection) (LinesDiscarded, error) {
	return s.discardPart(ctx, root, func(c daemonpb.NipaDaemonClient) (*daemonpb.RestoreLinesResponse, error) {
		return c.RestoreProperty(ctx, &daemonpb.RestorePropertyRequest{Root: root, Path: sel.Path, Hash: sel.Hash, Object: sel.Object, Property: sel.Property})
	})
}

func (s *Service) discardPart(ctx context.Context, root string, call func(daemonpb.NipaDaemonClient) (*daemonpb.RestoreLinesResponse, error)) (LinesDiscarded, error) {
	var undoID string
	changes, err := s.statusCall(ctx, root, func(c daemonpb.NipaDaemonClient) (*daemonpb.StatusResponse, error) {
		resp, err := call(c)
		undoID = resp.GetUndoId()
		return resp.GetStatus(), err
	})
	if err != nil {
		return LinesDiscarded{}, err
	}
	return LinesDiscarded{Changes: changes, UndoID: undoID}, nil
}

// UndoDiscardLines takes back the last DiscardLines or DiscardProperty of a
// clone, unless the file changed since.
func (s *Service) UndoDiscardLines(ctx context.Context, root, undoID string) (Changes, error) {
	return s.statusCall(ctx, root, func(c daemonpb.NipaDaemonClient) (*daemonpb.StatusResponse, error) {
		return c.UndoRestoreLines(ctx, &daemonpb.UndoRestoreLinesRequest{Root: root, UndoId: undoID})
	})
}

func (s *Service) statusCall(ctx context.Context, root string, call func(daemonpb.NipaDaemonClient) (*daemonpb.StatusResponse, error)) (Changes, error) {
	client, err := s.client(ctx, root)
	if err != nil {
		return Changes{}, err
	}
	resp, err := call(client)
	if err != nil {
		s.dropIfDisconnected(err)
		return Changes{}, cleanError(err)
	}
	return toChanges(resp), nil
}

func toChanges(resp *daemonpb.StatusResponse) Changes {
	added := map[string]bool{}
	for _, p := range resp.GetAdded() {
		added[p] = true
	}
	out := Changes{
		Branch:           resp.GetBranch(),
		Staged:           []FileChange{},
		Unstaged:         []FileChange{},
		Conflicts:        append([]string{}, resp.GetConflicts()...),
		Resolved:         append([]string{}, resp.GetResolved()...),
		Pending:          resp.GetPending(),
		PendingRemaining: int(resp.GetPendingRemaining()),
		LineEndings:      toLineEndings(resp.GetLineEndings()),
	}
	if head := resp.GetHead(); head != nil {
		out.Detached = head.GetName()
		out.DetachedKind = head.GetKind()
	}
	if ext := resp.GetExternals(); len(ext) > 0 {
		out.Externals = toExternals(ext)
	}
	for _, p := range resp.GetStaged() {
		status := "modified"
		if added[p] {
			status = "added"
		}
		out.Staged = append(out.Staged, change(p, status))
	}
	for _, p := range resp.GetDeleted() {
		out.Staged = append(out.Staged, change(p, "deleted"))
	}
	for _, p := range resp.GetModified() {
		out.Unstaged = append(out.Unstaged, change(p, "modified"))
	}
	for _, p := range resp.GetMissing() {
		out.Unstaged = append(out.Unstaged, change(p, "deleted"))
	}
	for _, p := range resp.GetUntracked() {
		out.Unstaged = append(out.Unstaged, change(p, "untracked"))
	}
	byPath := func(list []FileChange) func(i, j int) bool {
		return func(i, j int) bool { return list[i].Path < list[j].Path }
	}
	sort.Slice(out.Staged, byPath(out.Staged))
	sort.Slice(out.Unstaged, byPath(out.Unstaged))
	return out
}

func change(path, status string) FileChange {
	return FileChange{Path: path, Status: status, Kind: string(preview.Classify(path, false))}
}

// FileDiff diffs one working-copy file against the last synced version. A new
// untracked file is shown as a full addition; nil means the file has no
// change anymore.
func (s *Service) FileDiff(ctx context.Context, root, path string) (*FileDiff, error) {
	client, err := s.client(ctx, root)
	if err != nil {
		return nil, err
	}
	stream, err := client.DiffFiles(ctx, &daemonpb.DiffRequest{Root: root, Paths: []string{path}})
	if err != nil {
		s.dropIfDisconnected(err)
		return nil, cleanError(err)
	}
	var found *FileDiff
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			s.dropIfDisconnected(err)
			return nil, cleanError(err)
		}
		if f := ev.GetFailure(); f != nil {
			return nil, errors.New(f.GetMessage())
		}
		if file := ev.GetFile(); file != nil && found == nil && (file.GetPath() == path || file.GetOld().GetPath() == path) {
			found = toFileDiff(file)
		}
	}
	if found != nil {
		return found, nil
	}
	resp, err := client.Status(ctx, &daemonpb.StatusRequest{Root: root})
	if err != nil {
		s.dropIfDisconnected(err)
		return nil, cleanError(err)
	}
	if !slices.Contains(resp.GetUntracked(), path) {
		return nil, nil
	}
	return s.untrackedDiff(ctx, client, root, path)
}

func (s *Service) untrackedDiff(ctx context.Context, client daemonpb.NipaDaemonClient, root, path string) (*FileDiff, error) {
	stream, err := client.ReadBlob(ctx, &daemonpb.ReadBlobRequest{Root: root, Blob: &daemonpb.BlobRef{Source: "working", Path: path}})
	if err != nil {
		s.dropIfDisconnected(err)
		return nil, cleanError(err)
	}
	var info *daemonpb.BlobInfo
	var content bytes.Buffer
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			s.dropIfDisconnected(err)
			return nil, cleanError(err)
		}
		switch {
		case ev.GetFailure() != nil:
			if ev.GetFailure().GetCode() == 404 {
				return nil, nil
			}
			return nil, errors.New(ev.GetFailure().GetMessage())
		case ev.GetInfo() != nil:
			info = ev.GetInfo()
			if info.GetIsBinary() || info.GetSizeBytes() > maxUntrackedText {
				return untrackedMeta(info), nil
			}
		default:
			content.Write(ev.GetData())
		}
	}
	if info == nil {
		return nil, nil
	}
	diff := untrackedMeta(info)
	diff.HunksOmitted = false
	if content.Len() == 0 {
		return diff, nil
	}
	text := content.String()
	noNewline := !strings.HasSuffix(text, "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	hunk := DiffHunk{NewStart: 1, NewLines: int64(len(lines)), Lines: make([]DiffLine, len(lines))}
	for i, line := range lines {
		hunk.Lines[i] = DiffLine{Kind: "added", New: int64(i + 1), Text: line}
	}
	hunk.Lines[len(lines)-1].NoNewline = noNewline
	diff.Hunks = []DiffHunk{hunk}
	diff.Additions = int64(len(lines))
	return diff, nil
}

func untrackedMeta(info *daemonpb.BlobInfo) *FileDiff {
	return &FileDiff{
		Path:         info.GetPath(),
		Status:       "added",
		Kind:         info.GetKind(),
		New:          &FileSide{Path: info.GetPath(), Size: info.GetSizeBytes(), Binary: info.GetIsBinary()},
		Hunks:        []DiffHunk{},
		HunksOmitted: !info.GetIsBinary(),
		Untracked:    true,
	}
}

func toFileDiff(f *daemonpb.DiffFile) *FileDiff {
	out := &FileDiff{
		Path:               f.GetPath(),
		Status:             f.GetStatus(),
		Kind:               f.GetKind(),
		Similarity:         int(f.GetSimilarity()),
		Old:                toSide(f.GetOld()),
		New:                toSide(f.GetNew()),
		Additions:          f.GetAdditions(),
		Deletions:          f.GetDeletions(),
		Hunks:              make([]DiffHunk, 0, len(f.GetHunks())),
		HunksOmitted:       f.GetHunksOmitted(),
		CountsApproximate:  f.GetCountsApproximate(),
		ContentUnavailable: f.GetContentUnavailable(),
		LineEndings:        f.GetLineEndings(),
	}
	if out.Status == "renamed" {
		out.OldPath = f.GetOld().GetPath()
	}
	for _, h := range f.GetHunks() {
		hunk := DiffHunk{
			OldStart: h.GetOldStart(),
			OldLines: h.GetOldLines(),
			NewStart: h.GetNewStart(),
			NewLines: h.GetNewLines(),
			Lines:    make([]DiffLine, 0, len(h.GetLines())),
		}
		for _, l := range h.GetLines() {
			hunk.Lines = append(hunk.Lines, DiffLine{
				Kind:      lineKind(l.GetKind()),
				Old:       l.GetOldLine(),
				New:       l.GetNewLine(),
				Text:      l.GetText(),
				NoNewline: l.GetNoNewline(),
			})
		}
		out.Hunks = append(out.Hunks, hunk)
	}
	return out
}

// lineKind maps the daemon's add/remove/context onto the GUI's names.
func lineKind(kind string) string {
	switch kind {
	case "add":
		return "added"
	case "remove":
		return "removed"
	}
	return "context"
}

func toSide(side *daemonpb.DiffFileSide) *FileSide {
	if side == nil {
		return nil
	}
	return &FileSide{
		Path:   side.GetPath(),
		Mode:   int(side.GetMode()),
		Size:   side.GetSizeBytes(),
		Binary: side.GetIsBinary(),
		Hash:   side.GetHash(),
	}
}
