package usecase

import (
	"context"
	"errors"
	"log/slog"
	"path"
	"strings"
	"sync"

	"github.com/nipalab/nipa/internal/diff"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/externals"
	"github.com/nipalab/nipa/internal/snow"
)

// ExternalCommitsLimit caps the commits a pin change lists between its old
// and new commit (docs/EXTERNALS.md 4.9.2).
const ExternalCommitsLimit = 50

// externalsCacheSize bounds the parsed .nipaexternals cache; it is cleared
// when full.
const externalsCacheSize = 256

// ExternalsOrigin locates the project whose .nipaexternals is shown, so its
// externals' URLs resolve: ../<project> against Org, an absolute URL is on
// this server when it names Host (the host[:port] the request reached) or one
// of the server's configured hosts (WithServerHosts).
type ExternalsOrigin struct {
	Org     string
	Project string
	Host    string
}

// ExternalTarget is a declared external as the web shows it. Org, Project,
// ProjectID, Rev and Path are set only when the URL names a project on this
// server that the caller can read.
type ExternalTarget struct {
	Entry     externals.Entry
	Org       string
	Project   string
	ProjectID snow.ID
	// Rev is the revision to browse the target at: the commit pin (a hex
	// pin resolved to its id), the commit of a followed tag, the branch of a
	// floating entry, or "" for the default branch.
	Rev string
	// Path is the folder of the target that the external mounts: root=,
	// else the URL path; "" for the project root.
	Path string
	// PinNotFound is set when the commit pin is not a commit of the target:
	// Rev is then empty and there is no revision to link to.
	PinNotFound bool
}

// TreeExternal is an external in a tree listing: Name and Path are where it
// is mounted in the listed project. SubPath is set for TreeListing.Inside
// only: the listed path below the external's mount.
type TreeExternal struct {
	Name    string
	Path    string
	SubPath string
	Target  ExternalTarget
}

// TreeListing is one directory of a commit for the web tree view.
// Externals are the externals declared directly in that directory (the
// parent boundary rule keeps their folders out of the tree, so they are
// added from the root .nipaexternals). Inside is set when the listed path is
// at or below a declared external; Node is then an empty directory when the
// parent tracks nothing there.
type TreeListing struct {
	Node      *domain.TreeNode
	History   *TreeHistory
	Externals []TreeExternal
	Inside    *TreeExternal
}

// ExternalPinChange is one external a diff adds, removes, re-pins or
// re-points, as the web shows it. Commits lists the target's commits from
// the new pin back to (excluding) the old one, newest first, at most
// ExternalCommitsLimit (CommitsTruncated when there are more); only when the
// caller can read the target on this server, both sides are commit pins of
// the same URL and the new commit descends from the old one along first
// parents.
//
// OldCommit and NewCommit are the commit pins resolved to commits of the
// readable target (a hex pin to its id), zero when a side is not a commit pin
// of that target: OldCommit is left zero when the change re-points the
// external to another URL, since the old pin belongs to the old target.
type ExternalPinChange struct {
	ExternalChange
	Target           ExternalTarget
	OldCommit        snow.ID
	NewCommit        snow.ID
	Commits          []*domain.CommitLogEntry
	CommitsTruncated bool
}

// externalProjectLookup finds a project by its org and project slugs.
type externalProjectLookup interface {
	ResolveBySlug(ctx context.Context, orgSlug, projectSlug string) (*domain.Organization, *domain.Project, error)
}

// WithExternalProjects lets tree listings and diffs link externals to the
// projects of this server they name.
func (b *Branch) WithExternalProjects(projects externalProjectLookup) *Branch {
	b.externalProjects = projects
	return b
}

// WithServerHosts names the host[:port]s an absolute external URL may use
// for this server (PUBLIC_BASE_URL), besides the host a request reached.
func (b *Branch) WithServerHosts(hosts ...string) *Branch {
	for _, h := range hosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			b.serverHosts = append(b.serverHosts, h)
		}
	}
	return b
}

// externalsCache keeps parsed .nipaexternals files by content (hash and
// encoding); nil means the content declares nothing (malformed or over
// MaxExternalsFileSize). Contents never change, so entries never go stale.
type externalsCache struct {
	mu    sync.Mutex
	files map[string]*externals.File
}

func (c *externalsCache) get(key string) (*externals.File, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	f, ok := c.files[key]
	return f, ok
}

func (c *externalsCache) put(key string, f *externals.File) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.files == nil || len(c.files) >= externalsCacheSize {
		c.files = make(map[string]*externals.File)
	}
	c.files[key] = f
}

// parseExternals returns the parsed .nipaexternals of one stored content,
// reading it through load on a cache miss. A file over MaxExternalsFileSize
// or that does not parse declares nothing (nil), like on the client and in
// the push check; a read failure only logs, so browsing never fails on it.
func (b *Branch) parseExternals(hash domain.Hash, encoding string, size int64, load func() ([]byte, error)) *externals.File {
	if size > MaxExternalsFileSize {
		return nil
	}
	key := encoding + ":" + hash.String()
	if f, ok := b.externalsFiles.get(key); ok {
		return f
	}
	data, err := load()
	if err != nil && !errors.Is(err, errExternalsTooLarge) {
		slog.Warn("reading .nipaexternals for the web view failed", "error", err)
		return nil
	}
	var file *externals.File
	if err == nil {
		if parsed, perr := externals.Parse(data); perr == nil {
			file = parsed
		}
	}
	b.externalsFiles.put(key, file)
	return file
}

func (b *Branch) externalsContent(projectID snow.ID) chunkExternalsContent {
	return chunkExternalsContent{chunks: b.chunks, branchRepo: b.branchRepo, projectID: projectID}
}

// fileExternals parses a root .nipaexternals file loaded with its chunk list.
func (b *Branch) fileExternals(ctx context.Context, projectID snow.ID, files []*domain.File) *externals.File {
	for _, f := range files {
		if f.Name != externals.FileName {
			continue
		}
		hashes := make([]domain.Hash, 0, len(f.Chunks))
		for _, ch := range f.Chunks {
			hashes = append(hashes, ch.Hash)
		}
		return b.parseExternals(f.Hash, f.Encoding, f.SizeBytes, func() ([]byte, error) {
			return b.externalsContent(projectID).read(ctx, f.Encoding, hashes)
		})
	}
	return nil
}

// TreeListing returns the readable directory at path like
// TreeAt/TreeAtWithHistory, plus the externals the commit's root
// .nipaexternals declares in it. Without the file the reads are those of
// TreeAt: a sub-directory listing reads the root listing it walks through
// anyway (ListTreeEntries instead of GetTreeChildByName, the same listing
// read), so the file costs a chunk list and chunk reads only when present,
// and none when its content was parsed before. A caller that cannot read the
// file sees no externals.
func (b *Branch) TreeListing(ctx context.Context, projectID snow.ID, rev, path string, withHistory bool, origin ExternalsOrigin) (*TreeListing, error) {
	return b.listTree(ctx, projectID, rev, path, withHistory, &origin)
}

// visibleExternal reports whether a declared external path may be shown:
// the caller may read it or something below it.
func visibleExternal(filter *PathFilter, p string) bool {
	return filter.All() || filter.Allow(p) || filter.CanDescend(p)
}

// shallowDirWithExternals is shallowDirAt that also returns the root's
// parsed .nipaexternals, read from the listings the walk reads anyway. node
// is nil when path does not exist.
func (b *Branch) shallowDirWithExternals(ctx context.Context, projectID, commitID snow.ID, dir string) (*domain.TreeNode, *externals.File, error) {
	commit, err := b.branchRepo.GetCommit(ctx, commitID)
	if err != nil {
		return nil, nil, err
	}
	root, err := b.branchRepo.GetTreeNode(ctx, commit.TreeID)
	if err != nil {
		return nil, nil, err
	}
	segments := splitPath(dir)
	if len(segments) == 0 {
		node, err := b.loadShallow(ctx, root)
		if err != nil {
			return nil, nil, err
		}
		return node, b.fileExternals(ctx, projectID, node.FileChildren), nil
	}
	entries, err := b.branchRepo.ListTreeEntries(ctx, root.ID)
	if err != nil {
		return nil, nil, err
	}
	var file *externals.File
	var node *domain.TreeNode
	for _, e := range entries {
		switch {
		case !e.IsDir && e.Name == externals.FileName:
			entry := e
			file = b.parseExternals(e.Hash, e.Encoding, e.SizeBytes, func() ([]byte, error) {
				return b.externalsContent(projectID).storedExternals(ctx, entry)
			})
		case e.IsDir && e.Name == segments[0]:
			node = &domain.TreeNode{ID: e.ID, Hash: e.Hash, Name: e.Name, Mode: e.Mode}
		}
	}
	if node == nil {
		return nil, file, nil
	}
	for _, segment := range segments[1:] {
		child, err := b.branchRepo.GetTreeChildByName(ctx, node.ID, segment)
		if domain.IsErrorNotFound(err) {
			return nil, file, nil
		}
		if err != nil {
			return nil, nil, err
		}
		node = child
	}
	node, err = b.loadShallow(ctx, node)
	return node, file, err
}

// addExternals fills listing.Externals and listing.Inside for dir from the
// parsed root file.
func (b *Branch) addExternals(ctx context.Context, listing *TreeListing, file *externals.File, dir string, filter *PathFilter, origin ExternalsOrigin) {
	if file == nil {
		return
	}
	projects := map[string]*domain.Project{}
	set := make(map[string]struct{})
	for _, e := range file.Entries() {
		if !visibleExternal(filter, e.Path) {
			continue
		}
		set[e.Path] = struct{}{}
		parent := path.Dir(e.Path)
		if parent == "." {
			parent = ""
		}
		if parent != dir {
			continue
		}
		listing.Externals = append(listing.Externals, TreeExternal{
			Name:   path.Base(e.Path),
			Path:   e.Path,
			Target: b.externalTarget(ctx, e, origin, projects),
		})
	}
	if dir == "" {
		return
	}
	if mount, ok := coveringExternal(set, dir); ok {
		e, _ := file.Lookup(mount)
		listing.Inside = &TreeExternal{
			Name:    path.Base(mount),
			Path:    mount,
			SubPath: strings.TrimPrefix(strings.TrimPrefix(dir, mount), "/"),
			Target:  b.externalTarget(ctx, e, origin, projects),
		}
	}
}

// isServerHost reports whether host (host[:port]) is this server.
func (b *Branch) isServerHost(host, requestHost string) bool {
	host = strings.ToLower(host)
	if host == strings.ToLower(requestHost) {
		return true
	}
	for _, h := range b.serverHosts {
		if host == h {
			return true
		}
	}
	return false
}

// externalTarget resolves an entry's URL to a readable project of this
// server. Projects are looked up once per org/project within one call
// (projects), a missing or unreadable one is left unresolved: the caller sees
// only the URL the file already shows.
func (b *Branch) externalTarget(ctx context.Context, e externals.Entry, origin ExternalsOrigin, projects map[string]*domain.Project) ExternalTarget {
	t := ExternalTarget{Entry: e}
	if b.externalProjects == nil {
		return t
	}
	ref, err := externals.ParseRef(e.URL)
	if err != nil || (ref.Kind == externals.RefAbsolute && !b.isServerHost(ref.Host, origin.Host)) {
		return t
	}
	host := origin.Host
	if host == "" {
		host = "localhost"
	}
	// The parent URL only anchors the resolution (its org for ../<project>);
	// it is never fetched, and the scheme does not matter here.
	res, err := ref.Resolve("https://" + host + "/" + origin.Org + "/" + origin.Project)
	if err != nil {
		return t
	}
	key := res.Org + "/" + res.Project
	project, seen := projects[key]
	if !seen {
		project = b.readableProject(ctx, res.Org, res.Project)
		projects[key] = project
	}
	if project == nil {
		return t
	}
	t.Org, t.Project, t.ProjectID = res.Org, res.Project, project.ID
	t.Path = e.Root
	if t.Path == "" {
		t.Path = res.Path
	}
	var ok bool
	t.Rev, ok = b.externalRev(ctx, project.ID, e)
	t.PinNotFound = !ok
	return t
}

// readableProject returns the project org/name when it exists and the caller
// may read it, else nil.
func (b *Branch) readableProject(ctx context.Context, org, name string) *domain.Project {
	_, project, err := b.externalProjects.ResolveBySlug(ctx, org, name)
	if err != nil {
		if !domain.IsErrorNotFound(err) {
			slog.Warn("resolving an external's project failed", "org", org, "project", name, "error", err)
		}
		return nil
	}
	if !b.permUc.HasProjectAccess(ctx, project.ID, domain.PermissionRead) {
		return nil
	}
	return project
}

// externalRev is the revision of a readable target to browse an entry at.
// ok is false for a commit pin that is not a commit of the target (a typo,
// another project's commit): there is nothing to browse at, and falling back
// to the default branch would show other content than the pin names.
func (b *Branch) externalRev(ctx context.Context, projectID snow.ID, e externals.Entry) (string, bool) {
	switch {
	case e.Commit != "":
		id, ok := b.pinCommitID(ctx, projectID, e.Commit)
		if !ok {
			return "", false
		}
		return id.Base36(), true
	case e.Float:
		return e.Branch, true
	case e.Tag != "" && b.tags != nil:
		if tag, err := b.tags.GetTagByName(ctx, projectID, e.Tag); err == nil {
			return tag.CommitID.Base36(), true
		}
	}
	return "", true
}

// pinCommitID resolves a commit pin (hex hash or base36 id) to a commit of
// the project.
func (b *Branch) pinCommitID(ctx context.Context, projectID snow.ID, pin string) (snow.ID, bool) {
	if hash, err := domain.ParseHashHex(pin); err == nil {
		commit, err := b.branchRepo.GetCommitByHash(ctx, projectID, hash)
		if err != nil {
			return 0, false
		}
		return commit.ID, true
	}
	id, err := snow.ParseBase36(pin)
	if err != nil {
		return 0, false
	}
	commit, err := b.commitByIDInProject(ctx, projectID, id)
	if err != nil {
		return 0, false
	}
	return commit.ID, true
}

// isCommitPin reports whether an ExternalChange side names a commit (not
// tag=, branch=, head or nothing).
func isCommitPin(pin string) bool {
	return pin != "" && pin != "head" && !strings.Contains(pin, "=")
}

// diffSideExternals parses one side of a .nipaexternals change: the bytes
// the diff loaded, or a read of its chunks when the diff could not load them.
func (b *Branch) diffSideExternals(ctx context.Context, projectID snow.ID, entry diff.Entry, data []byte, unavailable bool) *externals.File {
	if entry.IsBinary {
		return nil
	}
	return b.parseExternals(entry.Hash, entry.Encoding, entry.SizeBytes, func() ([]byte, error) {
		if !unavailable {
			return data, nil
		}
		return b.externalsContent(projectID).read(ctx, entry.Encoding, entry.ChunkHashes)
	})
}

// ExternalsChanges lists the externals a diff adds, removes, re-pins or
// re-points: the change of the root .nipaexternals among files (computed by
// CommitDiff, TreeDiffBetween or MergeRequest.Diff for the caller, so a
// caller that cannot read the file gets nothing), in the shape of the push
// webhook's externals_changed, with each target resolved and the commits
// between two commit pins when the caller can read the target. A diff
// without the file costs nothing; with it, the contents the diff loaded are
// parsed, then per changed external one project lookup and, for a readable
// commit-to-commit bump, two commit reads and one first-parent log read.
func (b *Branch) ExternalsChanges(ctx context.Context, projectID snow.ID, files []diff.FileDiff, origin ExternalsOrigin) []ExternalPinChange {
	var before, after *externals.File
	found := false
	for _, fd := range files {
		c := fd.Change
		oldPath := c.Old.Path
		if oldPath == "" {
			oldPath = c.Path
		}
		if c.Status != diff.Added && oldPath == externals.FileName {
			before = b.diffSideExternals(ctx, projectID, c.Old, fd.Old, fd.OldUnavailable || fd.Truncated)
			found = true
		}
		if c.Status != diff.Deleted && c.Path == externals.FileName {
			after = b.diffSideExternals(ctx, projectID, c.New, fd.New, fd.NewUnavailable || fd.Truncated)
			found = true
		}
	}
	if !found {
		return nil
	}
	changes := diffExternals(before, after)
	if len(changes) == 0 {
		return nil
	}
	projects := map[string]*domain.Project{}
	out := make([]ExternalPinChange, 0, len(changes))
	for _, c := range changes {
		var prev, next externals.Entry
		var hasPrev, hasNext bool
		if before != nil {
			prev, hasPrev = before.Lookup(c.Path)
		}
		if after != nil {
			next, hasNext = after.Lookup(c.Path)
		}
		entry := next
		if !hasNext {
			entry = prev
		}
		change := ExternalPinChange{ExternalChange: c, Target: b.externalTarget(ctx, entry, origin, projects)}
		if target := change.Target.ProjectID; target != 0 {
			if hasNext && isCommitPin(c.New) {
				change.NewCommit, _ = b.pinCommitID(ctx, target, c.New)
			}
			if hasPrev && isCommitPin(c.Old) && (!hasNext || prev.URL == next.URL) {
				change.OldCommit, _ = b.pinCommitID(ctx, target, c.Old)
			}
			if change.OldCommit != 0 && change.NewCommit != 0 {
				change.Commits, change.CommitsTruncated = b.commitsBetween(ctx, target, change.OldCommit, change.NewCommit)
			}
		}
		out = append(out, change)
	}
	return out
}

// pinCommits lists the commits from newPin back to oldPin (excluded) along
// first parents, at most ExternalCommitsLimit; nil when either pin is not a
// commit of the project or newPin does not descend from oldPin (a downgrade
// or an unrelated commit). The caller checked read access to the project.
func (b *Branch) pinCommits(ctx context.Context, projectID snow.ID, oldPin, newPin string) ([]*domain.CommitLogEntry, bool) {
	oldID, ok := b.pinCommitID(ctx, projectID, oldPin)
	if !ok {
		return nil, false
	}
	newID, ok := b.pinCommitID(ctx, projectID, newPin)
	if !ok {
		return nil, false
	}
	return b.commitsBetween(ctx, projectID, oldID, newID)
}

// commitsBetween is pinCommits over resolved commit ids.
func (b *Branch) commitsBetween(ctx context.Context, projectID, oldID, newID snow.ID) ([]*domain.CommitLogEntry, bool) {
	// Commit ids grow with time and a commit is created after its parents,
	// so a new pin with a smaller id cannot descend from the old one.
	if newID <= oldID {
		return nil, false
	}
	rows, err := b.branchRepo.CommitLogUntil(ctx, projectID, newID, oldID, ExternalCommitsLimit+1)
	if err != nil {
		slog.Warn("listing an external's commits failed", "error", err)
		return nil, false
	}
	if len(rows) > ExternalCommitsLimit {
		return rows[:ExternalCommitsLimit], true
	}
	if len(rows) == 0 {
		return nil, false
	}
	last := rows[len(rows)-1]
	if last.Parent1ID == nil || *last.Parent1ID != oldID {
		return nil, false
	}
	return rows, false
}
