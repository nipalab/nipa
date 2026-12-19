package localrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/nipalab/nipa/internal/client/domain"
	sqlcLocalrepo "github.com/nipalab/nipa/internal/repository/sqlc/localrepo"
)

const externalsStateKey = "externals_state"

// SaveExternalsState persists what the last externals sync applied per mount
// path (docs/EXTERNALS.md 4.3). A nil state or one without entries clears
// the record.
func (l *LocalRepo) SaveExternalsState(state *domain.ExternalsState) error {
	if l.db == nil {
		return errors.New("local repo not initialized")
	}
	q := sqlcLocalrepo.New(l.db)
	if state == nil || len(state.Entries) == 0 {
		return q.MetaDelete(context.Background(), externalsStateKey)
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return q.MetaSet(context.Background(), sqlcLocalrepo.MetaSetParams{Key: externalsStateKey, Value: string(data)})
}

// LoadExternalsState returns the recorded externals state; an empty one (no
// entries, non-nil map) when nothing was recorded.
func (l *LocalRepo) LoadExternalsState() (*domain.ExternalsState, error) {
	if l.db == nil {
		return nil, errors.New("local repo not initialized")
	}
	state := &domain.ExternalsState{Entries: map[string]domain.ExternalState{}}
	value, err := sqlcLocalrepo.New(l.db).MetaGet(context.Background(), externalsStateKey)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return state, nil
		}
		return nil, err
	}
	if err := json.Unmarshal([]byte(value), state); err != nil {
		return nil, err
	}
	if state.Entries == nil {
		state.Entries = map[string]domain.ExternalState{}
	}
	return state, nil
}
