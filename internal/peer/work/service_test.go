package work

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (f *fixture) service() Service {
	return Service{DB: f.server, Now: func() time.Time { return f.now }, Eligible: func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		return nil
	}}
}

func TestEveryWorkReadCommitsBeforeReturn(t *testing.T) {
	f := setup(t)
	s := f.service()
	f.run(t, "run-live", false)
	r := f.request("working_on", peer.Subject{Run: "run-live"})
	f.exec(t, `CREATE TRIGGER record_read BEFORE INSERT ON peer_read BEGIN SELECT RAISE(ABORT,'record read'); END`)
	if got, err := s.Ask(t.Context(), r.Binding, r.Request); err == nil || got.Answer != nil {
		t.Fatalf("recording result %+v, %v", got, err)
	}
	f.exec(t, `DROP TRIGGER record_read`)
	r.Request.Key = "next"
	r.Request.Topic = "next"
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	if err != nil || got.Answer == nil || got.State != "answered" {
		t.Fatalf("answer %+v, %v", got, err)
	}
	var target string
	if err = f.db.QueryRow("SELECT target FROM peer_read WHERE request_id=? AND as_member=?", got.ID, f.asker).Scan(&target); err != nil || target != "run-live" {
		t.Fatalf("recorded %q, %v", target, err)
	}
	f.exec(t, "UPDATE runs SET member_id=?", f.asker)
	again, err := s.Result(t.Context(), r.Binding, got.ID)
	if err != nil || again.Answer != nil || again.State != "unavailable" {
		t.Fatalf("after handoff %+v, %v", again, err)
	}
}

func TestPeerWorkUsesCurrentCarriedScope(t *testing.T) {
	for _, tc := range []struct {
		name    string
		subject peer.Subject
		source  domain.BranchSource
		visible bool
	}{
		{"path", peer.Subject{Path: "internal/feature"}, domain.BranchLaunch, false},
		{"session branch", peer.Subject{Branch: "trial"}, domain.BranchByAgent, false},
		{"fallback branch", peer.Subject{Branch: "trial"}, domain.BranchFallback, false},
		{"launch branch", peer.Subject{Branch: "trial"}, domain.BranchLaunch, true},
		{"working on session", peer.Subject{Run: "run-live"}, domain.BranchByAgent, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := setup(t)
			f.run(t, "run-live", false)
			if err := f.server.SetRunBranch(ctx, "run-live", "trial", tc.source); err != nil {
				t.Fatal(err)
			}
			f.diff(t, "run-live", `{"files":[{"path":"internal/feature/text"}]}`)
			s := f.service()
			s.Carry = carry.NewService(f.server, nil, nil)
			r := f.request("working_on", tc.subject)
			first, err := s.Ask(ctx, r.Binding, r.Request)
			if err != nil || first.Answer == nil {
				t.Fatalf("initial answer: %s, %v", first.State, err)
			}
			if _, err = f.server.AdoptCarriedTrees(ctx, f.owner, []domain.RunID{"run-live"}, "dev-test", f.now); err != nil {
				t.Fatal(err)
			}
			want := "unavailable"
			if tc.visible {
				want = "answered"
			}
			got, err := s.Result(ctx, r.Binding, first.ID)
			if err != nil || got.State != want || (got.Answer != nil) != tc.visible {
				t.Errorf("saved answer: %s, %v, want %s", got.State, err, want)
			}
			_, _, err = Lookup(ctx, f.tx(t, true), r, s.Carry, f.now)
			if tc.visible && err != nil || !tc.visible && !errors.Is(err, peer.ErrUnavailable) {
				t.Errorf("lookup: %v, want %s", err, want)
			}
		})
	}
}

func TestPeerWorkChecksBeforeSnapshot(t *testing.T) {
	f := setup(t)
	s := f.service()
	r := f.request("working_on", peer.Subject{Run: "run-live"})
	calls := 0
	s.Eligible = func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		calls++
		if calls > 1 {
			return peer.ErrUnavailable
		}
		return nil
	}
	f.exec(t, "DROP VIEW visible_runs")
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	if err != nil || got.Answer != nil || got.State != "unavailable" || calls < 2 {
		t.Fatalf("result %+v, %v, policy calls %d", got, err, calls)
	}
}

func TestPeerControllerSampleRechecksBeforePublication(t *testing.T) {
	f := setup(t)
	s := f.service()
	f.run(t, "run-live", false)
	r := f.request("owner_of", peer.Subject{Run: "run-live"})
	called := false
	s.Controller = func(_ context.Context, id domain.RunID) (domain.MemberID, error) {
		called = true
		f.exec(t, "UPDATE runs SET member_id=? WHERE id=?", f.asker, id)
		return f.owner, nil
	}
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	if err != nil || !called || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("result %+v, %v, sampled %v", got, err, called)
	}
}

func TestPeerWorkRequiresEligibility(t *testing.T) {
	f := setup(t)
	s := f.service()
	r := f.request("working_on", peer.Subject{Run: "run-live"})
	s.Eligible = nil
	if _, err := s.Ask(t.Context(), r.Binding, r.Request); !errors.Is(err, peer.ErrInvalid) {
		t.Fatalf("missing eligibility: %v", err)
	}
}

func TestWorkDeadlineAndRestartLeaveNoWait(t *testing.T) {
	f := setup(t)
	s := f.service()
	f.run(t, "run-live", false)
	r := f.request("owner_of", peer.Subject{Run: "run-live"})
	s.Controller = func(context.Context, domain.RunID) (domain.MemberID, error) {
		f.now = f.now.Add(2 * time.Second)
		return f.owner, nil
	}
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	if err != nil || got.State != "unavailable" || got.ExpiresAt != nil || got.Answer != nil {
		t.Fatalf("deadline %+v %v", got, err)
	}
	r.Request.Key, r.Request.Topic = "another", "another"
	rec, fresh, err := s.store().Reserve(t.Context(), r.Binding, r.Request)
	if err != nil || !fresh {
		t.Fatalf("reserve %+v %v", rec, err)
	}
	f.now = *rec.ExpiresAt
	var path string
	if err = f.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if err = f.server.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	f.server, s.DB = db, db
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	got, err = s.Result(t.Context(), r.Binding, rec.ID)
	if err != nil || got.State != "unavailable" || got.ExpiresAt != nil || got.Answer != nil {
		t.Fatalf("interrupted %+v %v", got, err)
	}
}

func TestPeerLookupTimeoutIsUnavailable(t *testing.T) {
	f := setup(t)
	s := f.service()
	r := f.request("working_on", peer.Subject{Run: "run-live"})
	s.Eligible = func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		return context.DeadlineExceeded
	}
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	if err != nil || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("timeout %+v %v", got, err)
	}
}

func TestPeerBusyControllerHonorsLookupDeadline(t *testing.T) {
	f := setup(t)
	s := f.service()
	f.run(t, "run-live", false)
	r := f.request("owner_of", peer.Subject{Run: "run-live"})
	blocked := make(chan struct{})
	defer close(blocked)
	called := false
	s.Controller = func(ctx context.Context, _ domain.RunID) (domain.MemberID, error) {
		called = true
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 2*time.Second {
			t.Fatal("controller requires a bounded deadline")
		}
		select {
		case <-blocked:
			return f.owner, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	if !called || err != nil || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("controller called=%v, result %+v, %v", called, got, err)
	}
	var count int
	if err = f.db.QueryRow("SELECT count(*) FROM peer_read WHERE as_member=? AND target='run-live'", f.asker).Scan(&count); err != nil || count != 1 {
		t.Fatalf("recorded reads at deadline %d, %v", count, err)
	}
}

func TestPeerControllerRequiresCommittedRead(t *testing.T) {
	f := setup(t)
	s := f.service()
	f.run(t, "run-live", false)
	r := f.request("owner_of", peer.Subject{Run: "run-live"})
	f.exec(t, `CREATE TRIGGER record_read BEFORE INSERT ON peer_read BEGIN SELECT RAISE(ABORT,'record read'); END`)
	called := false
	s.Controller = func(context.Context, domain.RunID) (domain.MemberID, error) {
		called = true
		return f.owner, nil
	}
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	if called || err == nil || got.Answer != nil {
		t.Fatalf("controller called=%v, result %+v, %v", called, got, err)
	}
}

func TestPeerControllerUsesOneRecordedRead(t *testing.T) {
	f := setup(t)
	s := f.service()
	f.run(t, "run-live", false)
	r := f.request("owner_of", peer.Subject{Run: "run-live"})
	s.Controller = func(context.Context, domain.RunID) (domain.MemberID, error) {
		var count int
		if err := f.db.QueryRow("SELECT count(*) FROM peer_read WHERE target='run-live'").Scan(&count); err != nil || count != 1 {
			t.Fatalf("reads before sampling %d, %v", count, err)
		}
		return f.owner, nil
	}
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	if err != nil || got.Answer == nil || got.State != "answered" {
		t.Fatalf("owner result %+v, %v", got, err)
	}
}

func TestPeerMuteDuringControllerSample(t *testing.T) {
	f := setup(t)
	s := f.service()
	f.run(t, "run-live", false)
	ctx := t.Context()
	r := f.request("owner_of", peer.Subject{Run: "run-live"})
	d := &domain.Device{Member: f.owner, Provider: "github", Subject: "owner", Label: "phone", Credential: "test-device", Status: domain.DeviceApproved}
	if err := f.server.BindIdentity(ctx, &domain.Identity{Member: f.owner, Provider: d.Provider, Subject: d.Subject, Login: d.Subject}); err != nil {
		t.Fatal(err)
	}
	if err := f.server.RegisterDevice(ctx, d); err != nil {
		t.Fatal(err)
	}
	policy := store.PeerPolicyStore{DB: f.server, Now: s.Now, SignedIn: func(context.Context, *sql.Tx, domain.MemberID) (bool, error) { return true, nil }}
	device := peer.Device{ID: d.ID, Member: f.owner}
	if err := policy.Enroll(ctx, device, f.ws); err != nil {
		t.Fatal(err)
	}
	s.Controller = func(ctx context.Context, _ domain.RunID) (domain.MemberID, error) {
		return f.owner, policy.SetMute(ctx, device, f.ws, f.asker, 0, true)
	}
	got, err := s.Ask(ctx, r.Binding, r.Request)
	if err != nil || got.ID == "" || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("result %+v, %v", got, err)
	}
	var count int
	if err = f.db.QueryRow("SELECT COUNT(*) FROM peer_read WHERE request_id=?", got.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("recorded reads %d, %v", count, err)
	}
}

func TestPeerRetryDuringControllerHandoff(t *testing.T) {
	f := setup(t)
	s := f.service()
	f.run(t, "run-live", false)
	r := f.request("owner_of", peer.Subject{Run: "run-live"})
	var retry store.PeerReceipt
	s.Controller = func(ctx context.Context, id domain.RunID) (domain.MemberID, error) {
		f.exec(t, "UPDATE runs SET member_id=? WHERE id=?", f.asker, id)
		var err error
		retry, err = s.Ask(ctx, r.Binding, r.Request)
		if err != nil {
			t.Fatal(err)
		}
		return f.owner, nil
	}
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	if err != nil || got.ID == "" || got.ID != retry.ID {
		t.Fatalf("original %+v, %v, retry %+v", got, err, retry)
	}
	for _, result := range []store.PeerReceipt{got, retry} {
		if result.State != "unavailable" || result.Answer != nil || result.ExpiresAt != nil {
			t.Fatalf("result %+v", result)
		}
	}
	var reads, closed int
	err = f.db.QueryRow(`SELECT (SELECT count(*) FROM peer_read WHERE request_id=?),
		(SELECT count(*) FROM audit WHERE target=? AND method='assistant.peer.unavailable')`, got.ID, got.ID).Scan(&reads, &closed)
	if err != nil || reads != 1 || closed != 1 {
		t.Fatalf("reads=%d terminal records=%d: %v", reads, closed, err)
	}
}

func TestPeerBusyWriterHonorsLookupDeadline(t *testing.T) {
	f := setup(t)
	s := f.service()
	r := f.request("working_on", peer.Subject{Run: "run-live"})
	writer := f.tx(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := s.Ask(ctx, r.Binding, r.Request)
	if elapsed := time.Since(start); elapsed > 2*time.Second || err != nil || got.State != "unavailable" || got.ExpiresAt != nil {
		t.Fatalf("busy writer: %v in %v, %v", got, elapsed, err)
	}
	resultCtx, stop := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer stop()
	start = time.Now()
	got, err = s.Result(resultCtx, r.Binding, "prq-test")
	if elapsed := time.Since(start); elapsed > 2*time.Second || err != nil || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("busy result: %v in %v, %v", got, elapsed, err)
	}
	if err = writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	var requests int
	if err = f.db.QueryRow("SELECT count(*) FROM peer_request").Scan(&requests); err != nil || requests != 0 {
		t.Fatalf("requests after timeout: %d, %v", requests, err)
	}
}

func TestPeerBusyFinishKeepsOneAnswer(t *testing.T) {
	f := setup(t)
	s := f.service()
	f.run(t, "run-live", false)
	r := f.request("owner_of", peer.Subject{Run: "run-live"})
	released := make(chan error, 1)
	s.Controller = func(context.Context, domain.RunID) (domain.MemberID, error) {
		writer := f.tx(t, false)
		time.AfterFunc(450*time.Millisecond, func() { released <- writer.Rollback() })
		return f.owner, nil
	}
	got, err := s.Ask(t.Context(), r.Binding, r.Request)
	select {
	case releaseErr := <-released:
		if releaseErr != nil {
			t.Fatal(releaseErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("writer release deadline")
	}
	again, retryErr := s.Ask(t.Context(), r.Binding, r.Request)
	if err != nil || retryErr != nil || got.ID != again.ID || got.Answer == nil || again.Answer == nil ||
		got.State != "answered" || again.State != "answered" || string(got.Answer.Facts) != string(again.Answer.Facts) {
		t.Fatalf("original %+v, %v, retry %+v, %v", got, err, again, retryErr)
	}
}
