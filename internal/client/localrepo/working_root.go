package localrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nipalab/nipa/internal/client/domain"
	sqlcLocalrepo "github.com/nipalab/nipa/internal/repository/sqlc/localrepo"
)

// WorkingRoot is the working root of the clone (nipa clone --root): the
// project folder its working copy shows as its root, the identity when it has
// none. The database row is authoritative; .nipa/config only carries a copy
// for display.
func (l *LocalRepo) WorkingRoot() (domain.WorkingRoot, error) {
	if l.db == nil {
		return domain.WorkingRoot{}, errors.New("local repo not initialized")
	}
	return readWorkingRoot(context.Background(), l.db)
}

func readWorkingRoot(ctx context.Context, db sqlcLocalrepo.DBTX) (domain.WorkingRoot, error) {
	prefix, err := sqlcLocalrepo.New(db).WorkingRootGet(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.WorkingRoot{}, nil
	}
	if err != nil {
		return domain.WorkingRoot{}, err
	}
	return domain.NewWorkingRoot(prefix)
}

// SetWorkingRoot records the working root of a new clone. The root is fixed
// for the life of the clone: setting the one it already has is a no-op, a
// different one is refused. The identity root writes nothing.
func (l *LocalRepo) SetWorkingRoot(root domain.WorkingRoot) error {
	if l.db == nil {
		return errors.New("local repo not initialized")
	}
	current, err := l.WorkingRoot()
	if err != nil {
		return err
	}
	if current == root {
		return nil
	}
	if !current.IsIdentity() || !root.IsIdentity() && l.hasTrackedRows() {
		return domain.NewUserError(fmt.Sprintf("the working copy root is fixed when cloning (it is %q)", displayRoot(current))).
			WithHint("clone again to show another folder of the project as the root", "nipa clone --root <path> <url> <target>")
	}
	if err := sqlcLocalrepo.New(l.db).WorkingRootSet(context.Background(), root.Prefix()); err != nil {
		return err
	}
	domain.SetWorkingRoot(l.target, root)
	return nil
}

func (l *LocalRepo) hasTrackedRows() bool {
	var n int
	if err := l.db.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM files LIMIT 1)`).Scan(&n); err != nil {
		return true
	}
	return n > 0
}

func displayRoot(w domain.WorkingRoot) string {
	if w.IsIdentity() {
		return "/"
	}
	return w.Prefix() + "/"
}
