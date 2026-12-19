package usecase

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/externals"
)

// ExternalsListOptions controls List.
type ExternalsListOptions struct {
	// Status runs a full status inside every checked-out external (hashing
	// its files) and reports "modified" ones.
	Status bool
}

// List describes the externals of the working copy at root and, recursively,
// those of each checked-out external. Without Status it reads only the
// nested configs and checked-out commits: no hashing, no network. Warnings
// are remarks about the files (local changes, unknown options).
func (x *Externals) List(ctx context.Context, root string, opts ExternalsListOptions) ([]clientDomain.ExternalInfo, []string, error) {
	var out []clientDomain.ExternalInfo
	var warnings []string
	err := x.listLevel(ctx, root, "", 0, opts, &out, &warnings)
	return out, warnings, err
}

func (x *Externals) listLevel(ctx context.Context, root, prefix string, depth int, opts ExternalsListOptions, out *[]clientDomain.ExternalInfo, warnings *[]string) error {
	lr := x.newLocal()
	defer func() { _ = lr.Close() }()
	if err := lr.Init(root); err != nil {
		return err
	}
	if !workingRootOf(root).IsIdentity() {
		return nil
	}
	cfg, err := lr.LoadConfig()
	if err != nil {
		return err
	}
	file, ws, err := readExternalsFile(root, lr)
	for _, w := range ws {
		*warnings = append(*warnings, prefix+w)
	}
	if err != nil {
		if depth == 0 {
			return err
		}
		*out = append(*out, clientDomain.ExternalInfo{Path: prefix + externals.FileName, State: clientDomain.ExternalStateError, Detail: err.Error()})
		return nil
	}
	state, err := lr.LoadExternalsState()
	if err != nil {
		return err
	}
	for _, e := range file.Entries() {
		info, nested := x.describe(ctx, lr, root, cfg, prefix, e, state, opts)
		*out = append(*out, info)
		if nested != "" && depth+1 < maxExternalsDepth {
			if err := x.listLevel(ctx, nested, prefix+e.Path+"/", depth+1, opts, out, warnings); err != nil {
				*out = append(*out, clientDomain.ExternalInfo{Path: prefix + e.Path + "/" + externals.FileName, State: clientDomain.ExternalStateError, Detail: err.Error()})
			}
		}
	}
	return nil
}

// describe builds one entry's info and returns the nested folder to list
// next ("" when there is none to look into).
func (x *Externals) describe(ctx context.Context, lr ExternalsLocalRepo, root string, cfg *clientDomain.Config, prefix string, e externals.Entry, state *clientDomain.ExternalsState, opts ExternalsListOptions) (clientDomain.ExternalInfo, string) {
	info := clientDomain.ExternalInfo{
		Path: prefix + e.Path, URL: e.URL, Commit: e.Commit, Tag: e.Tag, Branch: e.Branch,
		Float: e.Float, Root: e.Root, Sparse: e.Sparse, Optional: e.Optional,
	}
	res, err := e.Resolve(cfg.Url)
	if err != nil {
		info.State, info.Detail = clientDomain.ExternalStateError, err.Error()
		return info, ""
	}
	info.Resolved = res.URL
	if !inSparseSet(cfg.Sparse, e.Path) {
		info.State = clientDomain.ExternalStateOutsideSparse
		return info, ""
	}
	if err := checkParentTracks(lr, e.Path); err != nil {
		info.State, info.Detail = clientDomain.ExternalStateError, err.Error()
		return info, ""
	}
	// A linked mount point is not read through; a sync refuses it too.
	link, err := guardNestedTarget(root, e.Path, "sync")
	if err == nil && link != "" {
		err = refusedLinkError("sync", e.Path, e.Path, link)
	}
	if err != nil {
		info.State, info.Detail = clientDomain.ExternalStateError, err.Error()
		return info, ""
	}
	target := filepath.Join(root, filepath.FromSlash(e.Path))
	prev, had := state.Entries[e.Path]
	nested, err := inspectNested(x.newLocal, target)
	switch {
	case err != nil:
		info.State, info.Detail = clientDomain.ExternalStateError, err.Error()
		return info, ""
	case nested == nil:
		switch {
		case had && prev.Error != "" && prev.NoAccess:
			info.State, info.Detail = clientDomain.ExternalStateNoAccess, prev.Error
		case had && prev.Error != "":
			info.State, info.Detail = clientDomain.ExternalStateError, prev.Error
		case e.Optional:
			info.State, info.Detail = clientDomain.ExternalStateOptional, "not checked out; nipa externals sync --externals=all"
		default:
			info.State = clientDomain.ExternalStateMissing
		}
		return info, ""
	}
	info.CheckedOut = nested.commitID()
	info.Head = describeHead(nested.cfg)
	if !sameProject(nested.cfg.Url, res) || nested.cfg.Root != e.Root {
		info.State, info.Detail = clientDomain.ExternalStateError, "holds a working copy of "+describeNested(nested.cfg)
		return info, ""
	}
	want := wantState(e, res, x.now())
	switch {
	case !had || !prev.SamePin(want) || !prev.SameSource(want):
		info.State, info.Detail = clientDomain.ExternalStateOutOfDate, "the file changed since the last sync; nipa externals sync"
	case movedFrom(nested, e, prev) || (e.Pinned() && !nested.atCommit(e.Commit)):
		info.State = clientDomain.ExternalStateMoved
	case !prev.SameSparse(want):
		info.State, info.Detail = clientDomain.ExternalStateOutOfDate, "the sparse set changed since the last sync; nipa externals sync"
	case e.Pinned():
		info.State = clientDomain.ExternalStateOK
	default:
		info.State = clientDomain.ExternalStateNotPinned
	}
	if prev.Error != "" && info.State != clientDomain.ExternalStateOutOfDate {
		info.State, info.Detail = clientDomain.ExternalStateError, prev.Error
	}
	if opts.Status {
		x.addStatus(ctx, &info, target)
	}
	if e.Root != "" {
		return info, ""
	}
	return info, target
}

// addStatus runs a full status inside the nested copy; local changes turn an
// ok or not-pinned state into modified.
func (x *Externals) addStatus(ctx context.Context, info *clientDomain.ExternalInfo, target string) {
	lr := x.newLocal()
	defer func() { _ = lr.Close() }()
	wc, err := NewWorkingCopy(lr, target)
	if err == nil {
		info.Status, err = wc.Status(ctx)
	}
	if err != nil {
		info.State, info.Detail = clientDomain.ExternalStateError, err.Error()
		return
	}
	if statusDirty(info.Status) && (info.State == clientDomain.ExternalStateOK || info.State == clientDomain.ExternalStateNotPinned) {
		info.State = clientDomain.ExternalStateModified
	}
}

func statusDirty(st *clientDomain.Status) bool {
	return st.Pending != "" || len(st.Staged)+len(st.Added)+len(st.Deleted)+len(st.Modified)+len(st.Untracked)+len(st.Missing)+len(st.Conflicts) > 0
}

func describeHead(cfg *clientDomain.Config) string {
	if cfg.Head != nil {
		return cfg.Head.Describe()
	}
	return "branch " + cfg.Branch
}

// UnpinnedExternals counts the entries of root's .nipaexternals that a tag
// would not reproduce: floating and tag-only ones. A missing or malformed
// file counts none.
func UnpinnedExternals(root string) []string {
	if !workingRootOf(root).IsIdentity() {
		return nil
	}
	file, err := readExternalsDisk(root)
	if err != nil || file == nil {
		return nil
	}
	var out []string
	for _, e := range file.Entries() {
		if !e.Pinned() {
			out = append(out, e.Path)
		}
	}
	return out
}

// CheckExternalsFile parses the working .nipaexternals at root (nil when
// there is none) and returns the parse error as a user error.
func CheckExternalsFile(root string) error {
	_, err := readExternalsDisk(root)
	return err
}

func readExternalsDisk(root string) (*externals.File, error) {
	data, err := os.ReadFile(filepath.Join(root, externals.FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	file, err := externals.Parse(data)
	if err != nil {
		return nil, externalsParseError(err)
	}
	return file, nil
}
