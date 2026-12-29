package memberevent

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type batchFixture struct {
	t      *testing.T
	ctx    context.Context
	path   string
	db     *store.DB
	rec    *Recorder
	member domain.MemberID
	run    *domain.Run
	now    time.Time
}

// newBatchFixture is a member with a grant that answers questions and a
// session of theirs, recorded on a clock the test moves.
func newBatchFixture(t *testing.T) *batchFixture {
	t.Helper()
	f := &batchFixture{t: t, ctx: context.Background(), path: filepath.Join(t.TempDir(), "cloudfield.db"),
		now: time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)}
	f.open()
	ws := &domain.Workspace{Name: "proj"}
	if err := f.db.CreateWorkspace(f.ctx, ws); err != nil {
		t.Fatal(err)
	}
	m := &domain.Member{DisplayName: "ada", TailnetLogin: "ada@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := f.db.CreateMember(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := f.db.GrantWorkspace(f.ctx, ws.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SetGrant(f.ctx, store.GrantChange{Member: m.ID, Workspace: ws.ID,
		Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: store.GrantWriter{By: m.ID, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	f.member = m.ID
	f.run = &domain.Run{WorkspaceID: ws.ID, MemberID: m.ID, Task: "fix the auth bug", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := f.db.CreateRun(f.ctx, f.run); err != nil {
		t.Fatal(err)
	}
	return f
}

// open opens the store at f.path, as a server start does.
func (f *batchFixture) open() {
	f.t.Helper()
	db, err := storetest.Open(f.path)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = db.Close() })
	f.db = db
	f.rec = &Recorder{Store: db, Now: func() time.Time { return f.now }}
}

func (f *batchFixture) question(id, urgency string, deadline *time.Time) {
	f.t.Helper()
	if err := f.rec.Record(f.ctx, Event{Member: f.member, NeedKey: domain.QuestionNeed(id), Kind: KindQuestion, RunID: f.run.ID,
		Payload: store.MemberEventPayload{Urgency: urgency, Deadline: deadline}}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *batchFixture) finished() {
	f.t.Helper()
	if err := f.rec.Record(f.ctx, Event{Member: f.member, NeedKey: domain.ReportNeed(f.run.ID, f.now.UnixNano()), Kind: KindReport,
		Run: f.run, Payload: store.MemberEventPayload{Finished: true}}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *batchFixture) batches() []*store.WakeBatch {
	f.t.Helper()
	b, err := f.db.WakeBatches(f.ctx, f.member)
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (f *batchFixture) close() {
	f.t.Helper()
	if err := f.rec.CloseBatches(f.ctx); err != nil {
		f.t.Fatal(err)
	}
}

// A wake batch closes 2 minutes after it opens once it holds a blocking
// item, 10 minutes after otherwise, and 2 minutes before its earliest
// deadline when that is sooner.
func TestWakeBatchCloses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		urgency  string
		deadline time.Duration
		want     time.Duration
	}{
		{"blocking", protocol.QuestionUrgencyBlocking, 0, 2 * time.Minute},
		{"soon", protocol.QuestionUrgencySoon, 0, 10 * time.Minute},
		{"soon with a deadline in 5 minutes", protocol.QuestionUrgencySoon, 5 * time.Minute, 3 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBatchFixture(t)
			opened := f.now
			var deadline *time.Time
			if tc.deadline > 0 {
				d := opened.Add(tc.deadline)
				deadline = &d
			}
			f.question("q-1", tc.urgency, deadline)
			b := f.batches()
			if len(b) != 1 || b[0].State != store.WakeBatchOpen || !b[0].ClosesAt.Equal(opened.Add(tc.want)) {
				t.Fatalf("batches = %+v; want one open, closing at %v", b, opened.Add(tc.want))
			}
			f.now = opened.Add(tc.want - time.Nanosecond)
			f.close()
			if b = f.batches(); b[0].State != store.WakeBatchOpen {
				t.Fatalf("batch a moment before its close = %s; want open", b[0].State)
			}
			f.now = opened.Add(tc.want)
			f.close()
			if b = f.batches(); b[0].State != store.WakeBatchClosed || !b[0].ClosedAt.Equal(f.now) {
				t.Fatalf("batch at its close = %+v; want closed then", b[0])
			}
			// A closed batch waits for its consumer; the next wake event
			// opens a batch of its own.
			f.question("q-2", tc.urgency, nil)
			if b = f.batches(); len(b) != 2 || b[1].State != store.WakeBatchOpen || len(b[1].NeedKeys) != 1 || b[1].NeedKeys[0] != domain.QuestionNeed("q-2") {
				t.Fatalf("batches after a later event = %+v; want the closed one and a new open one", b)
			}
		})
	}
}

// A report read before its session moved on records no event; the
// session's current report does.
func TestAReportReadBeforeTheSessionMovedOnRecordsNothing(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	read, err := f.db.GetRun(f.ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	report := func(run *domain.Run) string {
		t.Helper()
		key := domain.ReportNeed(run.ID, run.StatusSeq)
		if rerr := f.rec.Record(f.ctx, Event{Member: f.member, NeedKey: key, Kind: KindReport, Run: run}); rerr != nil {
			t.Fatal(rerr)
		}
		return key
	}
	if _, err = f.db.UpdateRunStatus(f.ctx, f.run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	stale := report(read)
	if e, gerr := f.db.GetMemberEvent(f.ctx, f.member, stale); !errors.Is(gerr, store.ErrNotFound) {
		t.Fatalf("event of a report read before the session moved on = %+v, %v; want none", e, gerr)
	}
	now, err := f.db.GetRun(f.ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.GetMemberEvent(f.ctx, f.member, report(now)); err != nil {
		t.Fatalf("event of the session's current report: %v; want it recorded", err)
	}
}

// A finish never opens a batch; it rides along with an open one without
// moving its close. A blocking item that joins later brings the close
// forward to 2 minutes after the batch opened.
func TestAFinishRidesAlongAndNeverOpensABatch(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	f.finished()
	if b := f.batches(); len(b) != 0 {
		t.Fatalf("batches after a finish alone = %+v; want none", b)
	}
	opened := f.now
	f.question("q-1", protocol.QuestionUrgencySoon, nil)
	f.now = opened.Add(time.Minute)
	f.finished()
	b := f.batches()
	if len(b) != 1 || len(b[0].NeedKeys) != 2 || !b[0].ClosesAt.Equal(opened.Add(10*time.Minute)) {
		t.Fatalf("batches = %+v; want one holding the question and the later finish, closing 10 minutes after it opened", b)
	}
	f.question("q-2", protocol.QuestionUrgencyBlocking, nil)
	if b = f.batches(); len(b) != 1 || !b[0].Blocking || !b[0].ClosesAt.Equal(opened.Add(2*time.Minute)) {
		t.Fatalf("batches after a blocking item = %+v; want the same one closing 2 minutes after it opened", b)
	}
}

// An open batch outlives a restart: the next event after it joins the same
// batch, which keeps its close time.
func TestAnOpenBatchOutlivesARestart(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	opened := f.now
	f.question("q-1", protocol.QuestionUrgencySoon, nil)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.now = opened.Add(time.Minute)
	f.close()
	f.question("q-2", protocol.QuestionUrgencySoon, nil)
	b := f.batches()
	if len(b) != 1 || b[0].State != store.WakeBatchOpen || len(b[0].NeedKeys) != 2 || !b[0].ClosesAt.Equal(opened.Add(10*time.Minute)) {
		t.Fatalf("batches after a restart = %+v; want the one open batch holding both, closing 10 minutes after it opened", b)
	}
}
