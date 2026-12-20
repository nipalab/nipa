package usecase

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/diff"
)

// Paths inside the usecases are server paths (slash separated, relative to
// the project root): the local database, the manifest, pushes, locks and the
// stat cache all use them. A re-rooted working copy (nipa clone --root,
// docs/EXTERNALS.md 4.2.1) shows one project folder as its root, so every
// place that meets the disk maps through the working root of the clone
// (clientDomain.WorkingRootOf, recorded when the local repository opens it):
// tracked path to disk with diskRel/diskName/diskPath, walked or typed path to
// server with serverRel. Without a root all of them are the identity.

// workingRootOf is the working root of the working copy at root.
func workingRootOf(root string) clientDomain.WorkingRoot {
	return clientDomain.WorkingRootOf(root)
}

// outsideRootDir is where diskPath sends a server path outside the working
// root: a folder inside the metadata folder that nothing ever creates, so a
// read finds nothing there and nothing is ever written there (every write goes
// through diskName, which refuses such a path).
const outsideRootDir = "outside-root"

// diskRel maps the server path p to its slash-separated path relative to the
// working-copy folder; ok is false for a path outside the working root.
func diskRel(root, p string) (string, bool) {
	return workingRootOf(root).ToDisk(p)
}

// diskName is diskRel as an OS-separated name for the work tree, refusing a
// path outside the working root (it has no place on disk).
func diskName(root, p string) (string, error) {
	rel, ok := diskRel(root, p)
	if !ok || rel == "" {
		return "", outsideRootError(root, p)
	}
	return filepath.FromSlash(rel), nil
}

// diskPath is the absolute (or root-relative, as root is) disk path of the
// server path p, for reads and stats. A path outside the working root maps to
// a name below .nipa that never exists, so it reads as missing.
func diskPath(root, p string) string {
	rel, ok := diskRel(root, p)
	if !ok {
		return filepath.Join(root, nipaDir, outsideRootDir, filepath.FromSlash(p))
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

// belowRoot reports whether the server path p lies strictly below the
// working root: a folder that exists on disk as a folder of the working copy
// (the root itself and the folders above it are not).
func belowRoot(root, p string) bool {
	rel, ok := diskRel(root, p)
	return ok && rel != ""
}

// serverRel maps a slash-separated path relative to the working-copy folder
// (a walk, a user argument) to its server path.
func serverRel(root, rel string) string {
	return workingRootOf(root).ToServer(rel)
}

// displayPath is the path a user sees for the server path p: the disk path in
// the working copy, or the server path with a leading slash when p lies
// outside the working root.
func displayPath(root, p string) string {
	return workingRootOf(root).DiskOrServer(p)
}

// displayPaths is displayPath over a list (the list itself without a root).
func displayPaths(root string, paths []string) []string {
	wr := workingRootOf(root)
	if wr.IsIdentity() || paths == nil {
		return paths
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = wr.DiskOrServer(p)
	}
	return out
}

func outsideRootError(root, p string) error {
	wr := workingRootOf(root)
	return clientDomain.NewUserError(fmt.Sprintf("refusing to touch %q: it is outside the working copy root %q", p, wr.Prefix()+"/")).
		WithHint("a re-rooted working copy only holds the files below its root", "work on this path in a clone of the whole project")
}

// rootTargets maps the targets of a command (as typed, relative to the
// working-copy folder; "." for all of it, which becomes the root folder) to
// server paths. An empty target stays empty, for the command's own
// validation. Without a
// root they are returned as they are, so a command behaves exactly as before.
// Raw targets that do not normalize are kept for the command's own
// validation.
func rootTargets(root string, targets []string) []string {
	wr := workingRootOf(root)
	if wr.IsIdentity() || len(targets) == 0 {
		return targets
	}
	out := make([]string, len(targets))
	for i, t := range targets {
		n, err := normalizeTarget(t)
		if err != nil || t == "" {
			out[i] = t
			continue
		}
		out[i] = wr.ToServer(n)
	}
	return out
}

// rootFilters maps path filters the user gave (relative to the working-copy
// folder) to server path filters. In a re-rooted copy no filter, or the root
// as one, means the root folder, so a comparison never reaches past it.
func rootFilters(root string, filters []string) []string {
	wr := workingRootOf(root)
	if wr.IsIdentity() {
		return filters
	}
	if len(filters) == 0 {
		return []string{wr.Prefix()}
	}
	out := make([]string, len(filters))
	for i, f := range filters {
		out[i] = wr.ToServer(strings.Trim(strings.TrimPrefix(filepath.ToSlash(f), "./"), "/"))
	}
	return out
}

// displayDiffs maps the paths of file diffs to the user's (displayPath).
func displayDiffs(root string, files []diff.FileDiff) []diff.FileDiff {
	wr := workingRootOf(root)
	if wr.IsIdentity() {
		return files
	}
	for i := range files {
		c := &files[i].Change
		c.Path = wr.DiskOrServer(c.Path)
		if c.Old.Path != "" {
			c.Old.Path = wr.DiskOrServer(c.Old.Path)
		}
		if c.New.Path != "" {
			c.New.Path = wr.DiskOrServer(c.New.Path)
		}
	}
	return files
}

// refusePartialCheckout refuses an operation that needs a full checkout
// (merge, revert: verb is "merging" or "reverting") in a sparse, subdirectory
// or re-rooted clone. A re-rooted clone is a sparse checkout of its root to
// the server, so it is refused the same way, naming the root.
func refusePartialCheckout(cfg *clientDomain.Config, nu *clientDomain.NipaUrl, verb string) error {
	if cfg.Root != "" {
		return clientDomain.NewUserError(fmt.Sprintf("%s in a re-rooted clone (root %q) is not supported: it needs a full checkout", verb, cfg.Root+"/")).
			WithHint("this working copy only holds "+cfg.Root+"/ of the project", "run it in a full clone, or open a merge request")
	}
	if nu.Path != "" || len(cfg.Sparse) > 0 {
		return clientDomain.NewUserError(verb + " in a sparse or subdirectory clone is not supported yet")
	}
	return nil
}

// serverMessageInRoot rewrites the message of a server error for a
// re-rooted working copy: the server names paths as project paths
// ("src/a.bin", `nipa lock src/a.bin`), which the user knows by their
// working-copy path ("a.bin"). Every "<root>/" that starts a word (at the
// start, or after a quote, backquote, space or parenthesis) is dropped; a
// path outside the root keeps its project path. Without a root, or for an
// error that is not a client domain error, err is returned as is.
func serverMessageInRoot(root string, err error) error {
	wr := workingRootOf(root)
	if err == nil || wr.IsIdentity() {
		return err
	}
	var derr *clientDomain.Error
	if !errors.As(err, &derr) {
		return err
	}
	msg := stripRootPrefix(derr.Message, wr.Prefix()+"/")
	if msg == derr.Message {
		return err
	}
	out := *derr
	out.Message = msg
	out.Cause = err
	return &out
}

func stripRootPrefix(msg, prefix string) string {
	var b strings.Builder
	for i := 0; i < len(msg); {
		if strings.HasPrefix(msg[i:], prefix) && (i == 0 || strings.ContainsRune("\"'` (", rune(msg[i-1]))) {
			i += len(prefix)
			continue
		}
		b.WriteByte(msg[i])
		i++
	}
	return b.String()
}
