package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
)

// MaxExternalsFileSize caps the root .nipaexternals the server reads: a
// pushed file above it is refused, a stored one above it (written before the
// server checked) declares nothing.
const MaxExternalsFileSize = 64 << 10

// externalsBoundaryLimit caps the refused paths an error message spells out.
const externalsBoundaryLimit = 10

// externalsRoot is what a tree build saw of the root .nipaexternals: the
// file the change writes, the file of the base root listing, and whether the
// change removes it. The root is rebuilt by every change, so noting this
// costs no read.
type externalsRoot struct {
	pushed  *PushFileRow
	base    *domain.TreeEntry
	removed bool
}

// noteRootExternals records the root .nipaexternals while the root is built.
func noteRootExternals(find func(string) *domain.TreeEntry, pushed map[string]*PushFileRow, removed map[string]bool) externalsRoot {
	var x externalsRoot
	if row := pushed[externals.FileName]; row != nil {
		r := *row
		x.pushed = &r
	}
	if e := find(externals.FileName); e != nil && !e.IsDir {
		entry := *e
		x.base = &entry
	}
	x.removed = removed[externals.FileName]
	return x
}

// changed reports whether the change writes or removes the file.
func (x externalsRoot) changed() bool {
	return x.pushed != nil || (x.removed && x.base != nil)
}

// externalsContent reads the bytes of a root .nipaexternals: the one a change
// writes (its chunks are stored before the change is applied) or the one of
// the base tree.
type externalsContent interface {
	pushedExternals(ctx context.Context, row PushFileRow) ([]byte, error)
	storedExternals(ctx context.Context, entry domain.TreeEntry) ([]byte, error)
}

// chunkExternalsContent reads .nipaexternals through a project chunk reader
// (pack-aware, never the raw store) and the tree's chunk lists. texts holds
// contents that are not readable from storage yet (a text merge's result,
// stored but not recorded), by file hash.
type chunkExternalsContent struct {
	chunks     chunkReader
	branchRepo branchRepository
	projectID  snow.ID
	texts      map[domain.Hash][]byte
}

func (c chunkExternalsContent) pushedExternals(ctx context.Context, row PushFileRow) ([]byte, error) {
	if data, ok := c.texts[row.Hash]; ok {
		return data, nil
	}
	return c.read(ctx, row.Encoding, row.ChunkHashes)
}

func (c chunkExternalsContent) storedExternals(ctx context.Context, entry domain.TreeEntry) ([]byte, error) {
	lists, err := c.branchRepo.ListChunksByFiles(ctx, []int64{entry.ID})
	if err != nil {
		return nil, err
	}
	chunks := lists[entry.ID]
	hashes := make([]domain.Hash, 0, len(chunks))
	for _, ch := range chunks {
		hashes = append(hashes, ch.Hash)
	}
	return c.read(ctx, entry.Encoding, hashes)
}

// errExternalsTooLarge is a .nipaexternals whose decoded content passes
// MaxExternalsFileSize, whatever size its row claims.
var errExternalsTooLarge = errors.New("externals file too large")

func (c chunkExternalsContent) read(ctx context.Context, encoding string, hashes []domain.Hash) ([]byte, error) {
	if c.chunks == nil {
		return nil, domain.NewErrorInternalServer("reading .nipaexternals is not configured")
	}
	if prefetcher, ok := c.chunks.(chunkPrefetcher); ok && len(hashes) > 1 {
		if err := prefetcher.Prefetch(ctx, c.projectID, hashes); err != nil {
			return nil, err
		}
	}
	var out []byte
	for _, hash := range hashes {
		data, err := c.chunks.Get(ctx, c.projectID, hash)
		if err != nil {
			return nil, err
		}
		if out, err = chunker.DecodeAppend(out, encoding, data); err != nil {
			return nil, err
		}
		if len(out) > MaxExternalsFileSize {
			return nil, errExternalsTooLarge
		}
	}
	return out, nil
}

func externalsTooLarge() error {
	return domain.NewErrorUser(fmt.Sprintf("%s is larger than %d KiB; keep one external per line and nothing else in it", externals.FileName, MaxExternalsFileSize>>10))
}

// newExternals parses the .nipaexternals the change leaves in the root: the
// pushed file (a malformed or oversized one refuses the change), or the base
// tree's when the change does not touch it (one that does not parse, or is
// oversized, declares nothing, as on the client). It returns nil when the new
// tree has no such file. readBase=false skips the base read (nothing written
// could be inside an external).
func newExternals(ctx context.Context, x externalsRoot, content externalsContent, readBase bool) (*externals.File, error) {
	switch {
	case x.pushed != nil:
		if x.pushed.SizeBytes > MaxExternalsFileSize {
			return nil, externalsTooLarge()
		}
		data, err := content.pushedExternals(ctx, *x.pushed)
		if errors.Is(err, errExternalsTooLarge) {
			return nil, externalsTooLarge()
		}
		if err != nil {
			return nil, err
		}
		file, err := externals.Parse(data)
		var perr *externals.ParseError
		if errors.As(err, &perr) {
			return nil, domain.NewErrorUser(perr.Error())
		}
		return file, err
	case x.base != nil && !x.removed && readBase:
		if x.base.SizeBytes > MaxExternalsFileSize {
			return nil, nil
		}
		data, err := content.storedExternals(ctx, *x.base)
		if errors.Is(err, errExternalsTooLarge) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		file, err := externals.Parse(data)
		if err != nil {
			return nil, nil
		}
		return file, nil
	}
	return nil, nil
}

// checkExternals refuses a change whose root .nipaexternals is malformed or
// that writes a file at or below a path the new tree declares as an
// external (docs/EXTERNALS.md 4.2, 4.9). The cost follows the change: the
// tree build already read the root listing, so a tree without the file costs
// nothing more; with it, one read of the small file (the pushed content, or
// the base one's chunk list and chunks), then one set lookup per ancestor of
// each written path. Removals are always allowed. It returns the parsed new
// file (nil without one) for callers that report what changed.
func checkExternals(ctx context.Context, root *pushTreeNode, files []*domain.PushFile, content externalsContent) (*externals.File, error) {
	file, err := newExternals(ctx, root.externals, content, len(files) > 0)
	if err != nil || file == nil {
		return file, err
	}
	return file, externalsBoundary(file.Paths(), files)
}

// externalsBoundary refuses written paths covered by a declared external
// (domain.PrefixCovers, compared case-insensitively: on a case-insensitive
// file system Vendor/Ext/x is inside vendor/ext), naming the first few.
func externalsBoundary(declared []string, files []*domain.PushFile) error {
	if len(declared) == 0 {
		return nil
	}
	set := make(map[string]string, len(declared))
	for _, p := range declared {
		set[domain.FoldPath(p)] = p
	}
	var refused []string
	for _, f := range files {
		if ext, ok := coveringExternalFold(set, f.Path); ok {
			refused = append(refused, fmt.Sprintf("path %q is inside external %q declared in %s", f.Path, ext, externals.FileName))
		}
	}
	if len(refused) == 0 {
		return nil
	}
	sort.Strings(refused)
	suffix := ""
	if len(refused) > externalsBoundaryLimit {
		suffix = fmt.Sprintf(" (+%d more)", len(refused)-externalsBoundaryLimit)
		refused = refused[:externalsBoundaryLimit]
	}
	return domain.NewErrorUser(strings.Join(refused, "; ") + suffix + "; commit it in the external's own project instead")
}

// coveringExternal returns the declared path at or above path: one lookup per
// ancestor, whatever the number of externals.
func coveringExternal(set map[string]struct{}, path string) (string, bool) {
	for i := 0; i < len(path); i++ {
		if path[i] != '/' {
			continue
		}
		if _, ok := set[path[:i]]; ok {
			return path[:i], true
		}
	}
	if _, ok := set[path]; ok {
		return path, true
	}
	return "", false
}

// coveringExternalFold is coveringExternal over a set keyed by
// domain.FoldPath (values are the declared paths): the folded path's
// ancestors are its prefixes at slashes, so it is still one lookup per
// ancestor.
func coveringExternalFold(set map[string]string, path string) (string, bool) {
	folded := domain.FoldPath(path)
	for i := 0; i < len(folded); i++ {
		if folded[i] != '/' {
			continue
		}
		if ext, ok := set[folded[:i]]; ok {
			return ext, true
		}
	}
	ext, ok := set[folded]
	return ext, ok
}

// ExternalChange is one external a push adds, removes, re-pins or re-points
// (the push webhook's externals_changed). Old is empty for an added
// external, New for a removed one.
type ExternalChange struct {
	Path string
	URL  string
	Old  string
	New  string
}

// externalPin is how a change names an entry's target: the commit pin, else
// "tag=<name>" (follows a tag), "branch=<name>" (floating) or "head" (no
// option: the default branch head).
func externalPin(e externals.Entry) string {
	switch {
	case e.Commit != "":
		return e.Commit
	case e.Float:
		return "branch=" + e.Branch
	case e.Tag != "":
		return "tag=" + e.Tag
	}
	return "head"
}

// diffExternals lists the externals whose URL or pin differs between two
// parsed files (either may be nil), in path order.
func diffExternals(before, after *externals.File) []ExternalChange {
	old := map[string]externals.Entry{}
	if before != nil {
		for _, e := range before.Entries() {
			old[e.Path] = e
		}
	}
	var out []ExternalChange
	if after != nil {
		for _, e := range after.Entries() {
			prev, ok := old[e.Path]
			delete(old, e.Path)
			switch {
			case !ok:
				out = append(out, ExternalChange{Path: e.Path, URL: e.URL, New: externalPin(e)})
			case prev.URL != e.URL || externalPin(prev) != externalPin(e):
				out = append(out, ExternalChange{Path: e.Path, URL: e.URL, Old: externalPin(prev), New: externalPin(e)})
			}
		}
	}
	for _, e := range old {
		out = append(out, ExternalChange{Path: e.Path, URL: e.URL, Old: externalPin(e)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// externalsChanges computes the push webhook's externals_changed: only for a
// change that writes or removes the root .nipaexternals, reading the base
// file once. after is the parsed pushed file (nil when removed). A base file
// that cannot be read or parsed counts as empty; a read failure only logs.
func externalsChanges(ctx context.Context, x externalsRoot, after *externals.File, content externalsContent) []ExternalChange {
	if !x.changed() {
		return nil
	}
	var before *externals.File
	if x.base != nil && x.base.SizeBytes <= MaxExternalsFileSize {
		data, err := content.storedExternals(ctx, *x.base)
		if err != nil {
			slog.Warn("reading the previous .nipaexternals for the webhook payload failed", "error", err)
		} else if f, err := externals.Parse(data); err == nil {
			before = f
		}
	}
	return diffExternals(before, after)
}
