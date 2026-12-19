package usecase

import (
	"context"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/externals"
)

// hostOps runs the nested operations through the ordinary usecases, with one
// connection (and one login check) per server for the whole run, so a
// cross-server external prompts once per host and a missing login fails the
// externals of that host only.
type hostOps struct {
	x        *Externals
	progress []DownloadProgress
	conns    map[string]hostConn
}

type hostConn struct {
	conn *ExternalsConn
	err  error
}

func (h *hostOps) open(ctx context.Context, res externals.Resolved) (*ExternalsConn, error) {
	if c, ok := h.conns[res.Origin]; ok {
		return c.conn, c.err
	}
	conn, err := h.x.connect(ctx, res.Origin)
	if err == nil {
		if lerr := conn.Auth.MakeSureLoggedIn(ctx, res.Host); lerr != nil {
			if conn.Close != nil {
				_ = conn.Close()
			}
			conn, err = nil, lerr
		}
	}
	h.conns[res.Origin] = hostConn{conn: conn, err: err}
	return conn, err
}

func (h *hostOps) close() {
	for _, c := range h.conns {
		if c.conn != nil && c.conn.Close != nil {
			_ = c.conn.Close()
		}
	}
	h.conns = map[string]hostConn{}
}

// withUpdate runs fn with an Update usecase on a fresh local repository.
func (h *hostOps) withUpdate(ctx context.Context, res externals.Resolved, force bool, fn func(*Update) error) error {
	conn, err := h.open(ctx, res)
	if err != nil {
		return err
	}
	lr := h.x.newLocal()
	defer func() { _ = lr.Close() }()
	return fn(NewUpdate(conn.Auth, conn.Client, lr).WithForce(force))
}

func (h *hostOps) clone(ctx context.Context, req externalClone) error {
	conn, err := h.open(ctx, req.res)
	if err != nil {
		return err
	}
	lr := h.x.newLocal()
	defer func() { _ = lr.Close() }()
	repo := NewRepo(conn.Auth, conn.Client, lr)
	if req.commitID != "" {
		return repo.CloneDetached(ctx, req.res.URL, req.res.Host, req.res.Org, req.res.Project, req.branch, req.root, req.commitID, req.head, req.sparse, req.target, h.progress...)
	}
	return repo.CloneRooted(ctx, req.res.URL, req.res.Host, req.res.Org, req.res.Project, req.branch, req.root, req.sparse, req.target, h.progress...)
}

func (h *hostOps) switchCommit(ctx context.Context, res externals.Resolved, target, commit string, force bool) error {
	return h.withUpdate(ctx, res, force, func(u *Update) error { return u.SwitchCommit(ctx, target, commit, h.progress...) })
}

func (h *hostOps) switchTag(ctx context.Context, res externals.Resolved, target, tag string, force bool) error {
	return h.withUpdate(ctx, res, force, func(u *Update) error { return u.SwitchTag(ctx, target, tag, h.progress...) })
}

func (h *hostOps) switchBranch(ctx context.Context, res externals.Resolved, target, branch string, force bool) error {
	return h.withUpdate(ctx, res, force, func(u *Update) error { return u.Switch(ctx, target, branch, h.progress...) })
}

func (h *hostOps) update(ctx context.Context, res externals.Resolved, target string, force bool) (UpdateResult, error) {
	var result UpdateResult
	err := h.withUpdate(ctx, res, force, func(u *Update) error {
		var err error
		result, err = u.RunResult(ctx, target, h.progress...)
		return err
	})
	return result, err
}

func (h *hostOps) setSparse(target string, sparse []string) error {
	lr := h.x.newLocal()
	defer func() { _ = lr.Close() }()
	return NewUpdate(nil, nil, lr).SetSparse(target, sparse)
}

func (h *hostOps) branchHead(ctx context.Context, res externals.Resolved, branch string) (string, string, error) {
	conn, err := h.open(ctx, res)
	if err != nil {
		return "", "", err
	}
	return NewRepo(conn.Auth, conn.Client, nil).resolveBranchHead(ctx, res.Org, res.Project, branch)
}

func (h *hostOps) tagCommit(ctx context.Context, res externals.Resolved, tag string) (string, error) {
	conn, err := h.open(ctx, res)
	if err != nil {
		return "", err
	}
	t, err := conn.Client.GetTagByName(ctx, res.Org, res.Project, tag)
	if err != nil {
		return "", err
	}
	if t == nil || t.CommitID == "" {
		return "", clientDomain.NewUserError("tag " + tag + " not found")
	}
	return t.CommitID, nil
}
