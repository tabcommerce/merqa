package themestorage

import (
	"context"
	"errors"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

type State struct {
	Phase string
	Epoch int64
}

func (m Migration) State(ctx context.Context) (State, error) {
	r, err := sqlc.New(m.DB).ThemeStorageControl(ctx)
	return State{r.Phase, r.Epoch}, err
}

func (m Migration) Freeze(ctx context.Context) (State, error) {
	r, err := sqlc.New(m.DB).FreezeThemeStorage(ctx)
	return State{r.Phase, r.Epoch}, err
}

func (m Migration) Resume(ctx context.Context, epoch int64) (State, error) {
	r, err := sqlc.New(m.DB).ResumeThemeStorage(ctx, epoch)
	return State{r.Phase, r.Epoch}, err
}

// Promote rechecks all live hashes and bytes while manifest writes are
// fenced. The final epoch CAS rejects two operators resuming or promoting
// the same run concurrently.
func (m Migration) Promote(ctx context.Context, epoch int64, limit int) (State, error) {
	state, err := m.State(ctx)
	if err != nil {
		return state, err
	}
	if state.Phase != "frozen_legacy" || state.Epoch != epoch {
		return state, errors.New("promotion requires the matching frozen legacy epoch")
	}
	var cursor []byte
	for {
		batch, err := m.Step(ctx, Reconcile, cursor, limit)
		if err != nil {
			return state, err
		}
		if len(batch.Issues) > 0 {
			return state, errors.New("promotion found missing or damaged objects; run reconcile for details")
		}
		if batch.Done {
			break
		}
		cursor = batch.After
	}
	if _, err := m.ReconcilePrivateReferences(ctx, limit); err != nil {
		return state, err
	}
	r, err := sqlc.New(m.DB).PromoteThemeStorage(ctx, epoch)
	return State{r.Phase, r.Epoch}, err
}
