package treeupgrade

import (
	"context"
	"errors"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/stretchr/testify/require"
)

// fakeMigrator models golang-migrate's version bookkeeping: migrations run
// one at a time up to latest, a failing one leaves its version dirty.
type fakeMigrator struct {
	version uint
	none    bool
	dirty   bool
	latest  uint
	// fail makes the migration to this version fail (left dirty).
	fail     uint
	failErr  error
	versErr  error
	forceErr error
	calls    []string
}

func (f *fakeMigrator) Version() (uint, bool, error) {
	if f.versErr != nil {
		return 0, false, f.versErr
	}
	if f.none {
		return 0, false, migrate.ErrNilVersion
	}
	return f.version, f.dirty, nil
}

func (f *fakeMigrator) step(to uint) error {
	if f.dirty {
		return migrate.ErrDirty{Version: int(f.version)}
	}
	start := f.version
	if f.none {
		start = 0
	}
	if to == start && !f.none {
		return migrate.ErrNoChange
	}
	for v := start + 1; v <= to; v++ {
		f.none = false
		f.version = v
		if v == f.fail {
			f.dirty = true
			return f.failErr
		}
	}
	return nil
}

func (f *fakeMigrator) Migrate(v uint) error {
	f.calls = append(f.calls, "migrate")
	if v < f.version && !f.none {
		return errors.New("down not expected")
	}
	return f.step(v)
}

func (f *fakeMigrator) Up() error {
	f.calls = append(f.calls, "up")
	return f.step(f.latest)
}

func (f *fakeMigrator) Force(v int) error {
	f.calls = append(f.calls, "force")
	if f.forceErr != nil {
		return f.forceErr
	}
	f.version, f.dirty, f.none = uint(v), false, false
	return nil
}

// world is the fake database: whether the old tables exist and what the
// gate did.
type world struct {
	present  int
	tables   int
	gated    int
	gateErr  error
	tableErr error
}

func (w *world) plan(m *fakeMigrator) Plan {
	return Plan{
		ListingsVersion: 33,
		DropVersion:     34,
		DroppedTables: func(context.Context) (int, int, error) {
			return w.present, w.tables, w.tableErr
		},
		Gate: func(context.Context) error {
			w.gated++
			if m.version != 33 || m.dirty {
				return errors.New("gate ran away from the listings version")
			}
			return w.gateErr
		},
	}
}

func TestUp_FreshDatabaseStopsAtTheListingsVersionFirst(t *testing.T) {
	m := &fakeMigrator{none: true, latest: 36}
	w := &world{tables: 9}
	require.NoError(t, Up(context.Background(), m, w.plan(m)))
	require.Equal(t, uint(36), m.version)
	require.Equal(t, 1, w.gated)
	require.Equal(t, []string{"migrate", "up"}, m.calls)
}

func TestUp_OldDatabase(t *testing.T) {
	m := &fakeMigrator{version: 20, latest: 34}
	w := &world{tables: 9}
	require.NoError(t, Up(context.Background(), m, w.plan(m)))
	require.Equal(t, uint(34), m.version)
	require.Equal(t, 1, w.gated)
}

func TestUp_ConvertedButNotDropped(t *testing.T) {
	m := &fakeMigrator{version: 33, latest: 34}
	w := &world{tables: 9}
	require.NoError(t, Up(context.Background(), m, w.plan(m)))
	require.Equal(t, uint(34), m.version)
	require.Equal(t, 1, w.gated)
	require.Equal(t, []string{"up"}, m.calls, "already at the listings version: no migrate call")
}

func TestUp_AlreadyDroppedSkipsTheGate(t *testing.T) {
	for _, v := range []uint{34, 35} {
		m := &fakeMigrator{version: v, latest: 36}
		w := &world{tables: 9}
		require.NoError(t, Up(context.Background(), m, w.plan(m)))
		require.Equal(t, uint(36), m.version)
		require.Zero(t, w.gated)
	}
	m := &fakeMigrator{version: 36, latest: 36}
	w := &world{}
	require.NoError(t, Up(context.Background(), m, w.plan(m)), "nothing pending")
}

func TestUp_GateFailureKeepsTheOldTables(t *testing.T) {
	m := &fakeMigrator{version: 10, latest: 34}
	w := &world{tables: 9, gateErr: errors.New("3 mismatches")}
	err := Up(context.Background(), m, w.plan(m))
	require.ErrorContains(t, err, "the old tree tables are kept: 3 mismatches")
	require.Equal(t, uint(33), m.version)
	require.False(t, m.dirty)
	require.NotContains(t, m.calls, "up")
}

func TestUp_DirtyDropVersion(t *testing.T) {
	t.Run("not applied: back to the listings version, gated, dropped", func(t *testing.T) {
		m := &fakeMigrator{version: 34, dirty: true, latest: 34}
		w := &world{present: 9, tables: 9}
		require.NoError(t, Up(context.Background(), m, w.plan(m)))
		require.Equal(t, 1, w.gated)
		require.Equal(t, uint(34), m.version)
		require.False(t, m.dirty)
	})
	t.Run("applied: marked clean, no gate", func(t *testing.T) {
		m := &fakeMigrator{version: 34, dirty: true, latest: 35}
		w := &world{present: 0, tables: 9}
		require.NoError(t, Up(context.Background(), m, w.plan(m)))
		require.Zero(t, w.gated)
		require.Equal(t, uint(35), m.version)
	})
	t.Run("half dropped is refused", func(t *testing.T) {
		m := &fakeMigrator{version: 34, dirty: true, latest: 34}
		w := &world{present: 4, tables: 9}
		require.ErrorContains(t, Up(context.Background(), m, w.plan(m)), "4 of the 9 tables")
		require.True(t, m.dirty)
	})
	t.Run("table inspection fails", func(t *testing.T) {
		m := &fakeMigrator{version: 34, dirty: true, latest: 34}
		w := &world{tableErr: errors.New("boom")}
		require.ErrorContains(t, Up(context.Background(), m, w.plan(m)), "boom")
	})
	t.Run("force fails", func(t *testing.T) {
		for _, present := range []int{0, 9} {
			m := &fakeMigrator{version: 34, dirty: true, latest: 34, forceErr: errors.New("no force")}
			w := &world{present: present, tables: 9}
			require.ErrorContains(t, Up(context.Background(), m, w.plan(m)), "no force")
		}
	})
}

func TestUp_OtherDirtyVersionsAreRefused(t *testing.T) {
	for _, v := range []uint{12, 33, 35} {
		m := &fakeMigrator{version: v, dirty: true, latest: 36}
		w := &world{tables: 9}
		require.ErrorContains(t, Up(context.Background(), m, w.plan(m)), "is dirty")
		require.Empty(t, m.calls)
	}
}

func TestUp_Errors(t *testing.T) {
	m := &fakeMigrator{versErr: errors.New("no table")}
	w := &world{}
	require.ErrorContains(t, Up(context.Background(), m, w.plan(m)), "no table")

	m = &fakeMigrator{version: 5, latest: 34, fail: 20, failErr: errors.New("bad sql")}
	require.ErrorContains(t, Up(context.Background(), m, w.plan(m)), "migrate to version 33: bad sql")

	m = &fakeMigrator{version: 33, latest: 34, fail: 34, failErr: errors.New("refused")}
	require.ErrorContains(t, Up(context.Background(), m, w.plan(m)), "migrate up: refused")

	m = &fakeMigrator{version: 33, latest: 34}
	plan := w.plan(m)
	plan.DropVersion = 40
	require.ErrorContains(t, Up(context.Background(), m, plan), "does not follow")
}

func TestPrepare_StopsBeforeTheDrop(t *testing.T) {
	m := &fakeMigrator{none: true, latest: 34}
	w := &world{tables: 9}
	state, err := Prepare(context.Background(), m, w.plan(m))
	require.NoError(t, err)
	require.Equal(t, State{Version: 33}, state)
	require.Equal(t, uint(33), m.version)

	m = &fakeMigrator{version: 34, latest: 34}
	state, err = Prepare(context.Background(), m, w.plan(m))
	require.NoError(t, err)
	require.Equal(t, State{Version: 34, Dropped: true}, state)
}
