package scheduler

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// watchedRows is the store, calling wrote after each write of a session's
// refusals, as a reader between two writes finds them.
type watchedRows struct {
	*store.DB
	wrote func()
}

func (w watchedRows) SetPublishRefusal(ctx context.Context, r domain.PublishRefusal) error {
	defer w.wrote()
	return w.DB.SetPublishRefusal(ctx, r)
}

func (w watchedRows) SetPublishRefusals(ctx context.Context, rows []domain.PublishRefusal) error {
	defer w.wrote()
	return w.DB.SetPublishRefusals(ctx, rows)
}

// The kept checkouts of a session's repositories are recorded together: no
// reader finds one without the others, so its parent and its owner are told
// of them once.
func TestKeptRepositoriesAreRecordedTogether(t *testing.T) {
	t.Parallel()
	e, row, _ := endedKeeping(t, keptError)
	if err := e.db.DeletePublishRefusal(t.Context(), row.ID, row.ID); err != nil {
		t.Fatal(err)
	}
	var seen []int
	e.sched.cfg.Store = watchedRows{e.db, func() { seen = append(seen, len(e.refusals(t, row.ID))) }}
	var kept []domain.PublishRefusal
	for _, key := range []domain.RunID{row.ID, domain.RepoKey(row.ID, 1)} {
		kept = append(kept, keptError(key).(*gitengine.FinalFailure).PublishRefusal)
	}
	e.sched.recordKeptCheckouts(t.Context(), row, kept)
	for _, n := range seen {
		if n == 1 {
			t.Fatalf("rows after each write = %v, want no reader to find one of the two", seen)
		}
	}
	if rows := e.refusals(t, row.ID); len(rows) != 2 {
		t.Fatalf("rows = %+v, want both repositories", rows)
	}
}
