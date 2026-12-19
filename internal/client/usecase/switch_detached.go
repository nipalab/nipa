package usecase

import (
	"context"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/snow"
)

// commitHashSearchLimit caps how many commits of the current branch a hex
// commit hash is looked up in (the server has no hash lookup RPC yet).
const commitHashSearchLimit = 1000

// commitWalker is the optional client capability SwitchCommit uses to turn a
// hex commit hash into a commit id.
type commitWalker interface {
	WalkCommits(ctx context.Context, org, project, startCommitID, stopCommitID string, limit int) ([]*clientDomain.CommitWalkEntry, error)
}

// detachedTarget is the commit a detached switch checks out and the head
// marker it records.
type detachedTarget struct {
	commitID   string
	commitHash string
	head       clientDomain.HeadRef
}

// SwitchTag checks out the commit a tag points at and detaches HEAD at the
// tag.
func (u *Update) SwitchTag(ctx context.Context, root, tagName string, progress ...DownloadProgress) (err error) {
	ctx, span := obs.StartSpan(ctx, "nipa.switch",
		attribute.String("nipa.tag", tagName))
	defer func() { obs.FinishSpan(span, err) }()
	tagName = strings.TrimSpace(tagName)
	return u.switchDetached(ctx, root, tagName == "", "tag name is required", "cannot switch to a tag with staged changes; push or reset them first",
		func(ctx context.Context, _ *clientDomain.Config, nu *clientDomain.NipaUrl) (detachedTarget, error) {
			tag, err := u.client.GetTagByName(ctx, nu.Org, nu.Project, tagName)
			if err != nil {
				return detachedTarget{}, err
			}
			return detachedTarget{commitID: tag.CommitID, head: clientDomain.HeadRef{Kind: clientDomain.HeadKindTag, Name: tag.Name}}, nil
		}, progress...)
}

// SwitchCommit checks out one commit, named by its base36 id or hex hash, and
// detaches HEAD at it (Config.Head kind "commit", Name = the commit id). It
// is what the externals sync uses for pinned externals.
func (u *Update) SwitchCommit(ctx context.Context, root, commit string, progress ...DownloadProgress) (err error) {
	ctx, span := obs.StartSpan(ctx, "nipa.switch",
		attribute.String("nipa.commit", commit))
	defer func() { obs.FinishSpan(span, err) }()
	commit = strings.TrimSpace(commit)
	return u.switchDetached(ctx, root, commit == "", "commit is required", "cannot switch to a commit with staged changes; push or reset them first",
		func(ctx context.Context, cfg *clientDomain.Config, nu *clientDomain.NipaUrl) (detachedTarget, error) {
			id, hash, err := u.resolveCommit(ctx, cfg, nu, commit)
			if err != nil {
				return detachedTarget{}, err
			}
			return detachedTarget{commitID: id, commitHash: hash, head: clientDomain.HeadRef{Kind: clientDomain.HeadKindCommit, Name: id}}, nil
		}, progress...)
}

func (u *Update) switchDetached(ctx context.Context, root string, empty bool, emptyMsg, stagedMsg string,
	resolve func(context.Context, *clientDomain.Config, *clientDomain.NipaUrl) (detachedTarget, error),
	progress ...DownloadProgress) (err error) {
	var effect *pushCacheEffect
	defer func() { pruneAfterPush(u.localRepo, effect, err) }()

	if err := u.localRepo.Init(root); err != nil {
		return err
	}
	unlock, err := lockShared(u.localRepo)
	if err != nil {
		return err
	}
	defer unlock()
	cfg, err := u.localRepo.LoadConfig()
	if err != nil {
		return err
	}
	if empty {
		return clientDomain.NewUserError(emptyMsg)
	}
	nu, err := clientDomain.ParseNipaUrl(cfg.Url)
	if err != nil {
		return err
	}
	staged, err := u.localRepo.ListStaged()
	if err != nil {
		return err
	}
	if len(staged) > 0 {
		return clientDomain.NewUserError(stagedMsg)
	}
	if err := u.client.Connect(ctx, nu.Origin); err != nil {
		return err
	}
	if err := u.auth.MakeSureLoggedIn(ctx, nu.Host); err != nil {
		return err
	}

	target, err := resolve(ctx, cfg, nu)
	if err != nil {
		return err
	}
	effect, err = u.syncTo(ctx, root, nu, cfg.Sparse, syncGoal{commitID: target.commitID, detached: true}, progress...)
	if err != nil {
		return err
	}
	head := target.head
	cfg.Head = &head
	if err := u.localRepo.SaveConfig(*cfg); err != nil {
		return err
	}
	return u.localRepo.SaveCommit(target.commitID, target.commitHash)
}

// checkedOutHashIs reports whether the checked-out commit id has the hash
// want. Clone, update and a switch by commit id record the checked-out commit
// without its hash, so a hash naming it is resolved with one single-entry
// walk from it (the walk starts at, and includes, that commit). A failed walk only means "no match": the branch lookup that
// follows reports its own errors.
func checkedOutHashIs(ctx context.Context, walker commitWalker, nu *clientDomain.NipaUrl, commitID, want string) bool {
	entries, err := walker.WalkCommits(ctx, nu.Org, nu.Project, commitID, "", 1)
	if err != nil || len(entries) == 0 || entries[0] == nil {
		return false
	}
	return strings.EqualFold(entries[0].Hash, want)
}

// resolveCommit turns a base36 commit id or a hex commit hash into the commit
// id (and the hash, when the input was one). A hash is matched against the
// checked-out commit first (its recorded hash, or one walk from its id when
// none was recorded), then looked up in the last commitHashSearchLimit
// commits of the clone's branch.
func (u *Update) resolveCommit(ctx context.Context, cfg *clientDomain.Config, nu *clientDomain.NipaUrl, ref string) (string, string, error) {
	hash, err := domain.ParseHashHex(ref)
	if err != nil {
		id, err := snow.ParseBase36(ref)
		if err != nil || id <= 0 {
			return "", "", clientDomain.NewUserError(fmt.Sprintf("invalid commit %q: expected a base36 commit id or hex hash", ref))
		}
		return id.Base36(), "", nil
	}
	want := hash.String()
	local, err := u.localRepo.LoadCommit()
	if err != nil || local == nil {
		local = &clientDomain.LocalCommit{}
	}
	if local.CommitID != "" && local.CommitHash == want {
		return local.CommitID, want, nil
	}
	notFound := clientDomain.NewUserError(fmt.Sprintf("commit %s not found in the last %d commits of branch %q", want, commitHashSearchLimit, cfg.Branch)).
		WithHint("pass the base36 commit id instead", "nipa log")
	walker, ok := u.client.(commitWalker)
	if !ok {
		return "", "", notFound
	}
	if local.CommitID != "" && local.CommitHash == "" && checkedOutHashIs(ctx, walker, nu, local.CommitID, want) {
		return local.CommitID, want, nil
	}
	if cfg.Branch == "" {
		return "", "", notFound
	}
	head, err := u.branchHead(ctx, nu, cfg.Branch)
	if err != nil {
		return "", "", err
	}
	if head == "" {
		return "", "", notFound
	}
	entries, err := walker.WalkCommits(ctx, nu.Org, nu.Project, head, "", commitHashSearchLimit)
	if err != nil {
		return "", "", err
	}
	for _, e := range entries {
		if e != nil && strings.EqualFold(e.Hash, want) {
			return e.ID, want, nil
		}
	}
	return "", "", notFound
}
