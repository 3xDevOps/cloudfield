package work

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/peer"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type fixture struct {
	db           *sql.DB
	server       *store.DB
	asker, owner domain.MemberID
	ws, extra    domain.WorkspaceID
	now          time.Time
}

func setup(t *testing.T) *fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "work.db")
	server, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := server.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_txlock=immediate&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	a, b := domain.Member{DisplayName: "A", Role: domain.RoleCollaborator}, domain.Member{DisplayName: "B", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{&a, &b} {
		if err := server.CreateMember(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	ws, extra := domain.Workspace{Name: "team"}, domain.Workspace{Name: "extra"}
	for _, w := range []*domain.Workspace{&ws, &extra} {
		if err := server.CreateWorkspace(t.Context(), w); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []domain.MemberID{a.ID, b.ID} {
		if err := server.GrantWorkspace(t.Context(), ws.ID, id, ""); err != nil {
			t.Fatal(err)
		}
	}
	return &fixture{db: db, server: server, asker: a.ID, owner: b.ID, ws: ws.ID, extra: extra.ID, now: time.Now().UTC()}
}

func (f *fixture) run(t *testing.T, id domain.RunID, extra bool) {
	t.Helper()
	r := domain.Run{ID: id, MemberID: f.owner, WorkspaceID: f.ws, Status: domain.RunRunning, Mode: domain.LaunchTUI, Task: "task text", Reason: "reason text", Title: "title text", Branch: "trial"}
	if extra {
		r.Extras = []domain.RunRepo{{WorkspaceID: f.extra, Name: "extra", Path: "/repos/extra"}}
	}
	if err := f.server.CreateRunWithID(t.Context(), &r); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) tx(t *testing.T, readonly bool) *sql.Tx {
	t.Helper()
	tx, err := f.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: readonly})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func (f *fixture) request(kind string, subject peer.Subject) peer.Record {
	deadline := f.now.Add(2 * time.Second)
	return peer.Record{
		ID: "prq-test", State: "pending", EffectiveKind: kind, CreatedAt: f.now, ExpiresAt: &deadline,
		Binding: peer.Binding{Member: f.asker, Turn: "first"},
		Request: peer.Request{Workspace: f.ws, To: f.owner, Kind: kind, Subject: subject, Topic: "trial", Key: "one"},
	}
}

func (f *fixture) lookup(t *testing.T, r peer.Record, wantErr error) (peer.Answer, []peer.Read) {
	t.Helper()
	tx := f.tx(t, true)
	a, reads, err := Lookup(t.Context(), tx, r, nil, f.now)
	if !errors.Is(err, wantErr) {
		t.Fatalf("lookup %s %+v: %v, want %v", r.Request.Kind, r.Request.Subject, err, wantErr)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, read := range reads {
		if read.AsMember != f.asker || !read.At.Equal(f.now) || read.Method == "" || read.Target == "" {
			t.Fatalf("read: %+v", read)
		}
	}
	if wantErr != nil {
		if !reflect.DeepEqual(a, peer.Answer{}) {
			t.Fatalf("unavailable: %+v", a)
		}
		return a, reads
	}
	if len(a.Cites) == 0 || len(a.Cites) > 5 || len(a.Facts) > 4096 || a.Kind != r.Request.Kind || a.ObservedAt.IsZero() {
		t.Fatalf("answer: %+v", a)
	}
	for _, citation := range a.Cites {
		found := false
		for _, read := range reads {
			if read.Method == citation.Method && read.Target == citation.Target && read.Version == citation.Version && read.Version != "" {
				found = true
			}
		}
		if !found {
			t.Fatalf("citation %+v missing read: %+v", citation, reads)
		}
	}
	return a, reads
}

func (f *fixture) recheck(t *testing.T, r peer.Record, reads []peer.Read, wantErr error) {
	t.Helper()
	tx := f.tx(t, false)
	if err := Recheck(t.Context(), tx, r, nil, reads); !errors.Is(err, wantErr) {
		t.Fatalf("recheck: %v, want %v", err, wantErr)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkReadsDoNotHoldWriteLock(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	r := f.request("working_on", peer.Subject{Run: "run-live"})
	tx := f.tx(t, true)
	_, reads, err := Lookup(t.Context(), tx, r, nil, f.now)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, "UPDATE runs SET status_seq=status_seq+1")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.recheck(t, r, reads, peer.ErrUnavailable)
}

func TestWorkRefusesViewerParticipant(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	r := f.request("working_on", peer.Subject{Run: "run-live"})
	for _, id := range []domain.MemberID{f.asker, f.owner} {
		f.exec(t, "UPDATE members SET role='viewer' WHERE id=?", id)
		if _, reads := f.lookup(t, r, peer.ErrUnavailable); len(reads) != 0 {
			t.Fatalf("work reads: %+v", reads)
		}
		f.exec(t, "UPDATE members SET role='collaborator' WHERE id=?", id)
	}
}

func TestWorkMatchesAskerViewIncludingExtras(t *testing.T) {
	f := setup(t)
	f.run(t, "run-first", true)
	r := f.request("owner_of", peer.Subject{Run: "run-first"})
	f.lookup(t, r, peer.ErrUnavailable)
	for _, id := range []domain.MemberID{f.asker, f.owner} {
		if err := f.server.GrantWorkspace(t.Context(), f.extra, id, ""); err != nil {
			t.Fatal(err)
		}
		if id == f.asker {
			f.lookup(t, r, peer.ErrUnavailable)
		}
	}
	_, reads := f.lookup(t, r, nil)
	f.recheck(t, r, reads, nil)
	f.exec(t, "DELETE FROM workspace_grants WHERE workspace_id=? AND member_id=?", f.extra, f.asker)
	f.recheck(t, r, reads, peer.ErrUnavailable)
	f.lookup(t, r, peer.ErrUnavailable)
	f.run(t, "run-visible", false)
	r.Request.Subject.Run = "run-visible"
	r.Request.Workspace = f.extra
	f.lookup(t, r, peer.ErrUnavailable)
	r.Request.Workspace = f.ws
	f.exec(t, "UPDATE runs SET spare=1 WHERE id='run-visible'")
	f.lookup(t, r, peer.ErrUnavailable)
}

func TestWorkProjectsOnlyTypedFacts(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	for _, s := range []peer.Subject{{Run: "run-live"}, {Branch: "trial"}} {
		r := f.request("working_on", s)
		a, reads := f.lookup(t, r, nil)
		if string(a.Facts) != `{"sessions":[{"run_id":"run-live","status":"running"}]}` || len(reads) != 1 || reads[0].Method != protocol.MethodRunList {
			t.Fatalf("facts %s, reads %+v", a.Facts, reads)
		}
		f.recheck(t, r, reads, nil)
	}
	f.lookup(t, f.request("working_on", peer.Subject{Branch: "tri%"}), peer.ErrUnavailable)
	f.exec(t, "UPDATE runs SET status='completed'")
	f.lookup(t, f.request("working_on", peer.Subject{Run: "run-live"}), peer.ErrUnavailable)
	f.exec(t, "UPDATE runs SET status='other'")
	f.lookup(t, f.request("working_on", peer.Subject{Run: "run-live"}), peer.ErrUnavailable)
}

func (f *fixture) diff(t *testing.T, run domain.RunID, payload string) {
	t.Helper()
	f.exec(t, `INSERT INTO events(id,ts,workspace_id,run_id,actor_id,type,payload) VALUES (lower(hex(randomblob(8))),?,?,?,?,'run.diff',?)`, f.now.Add(-time.Second).UnixNano(), f.ws, run, f.owner, payload)
}

func TestWorkingOnUsesLatestPrimaryDiffAndPathBoundary(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	r := f.request("working_on", peer.Subject{Path: "internal/feature"})
	f.diff(t, "run-live", `{"files":[{"path":"internal/featurex"}]}`)
	_, miss := f.lookup(t, r, peer.ErrUnavailable)
	if len(miss) != 2 || miss[1].Method != protocol.MethodWorkspaceTimeline {
		t.Fatalf("miss reads: %+v", miss)
	}
	f.diff(t, "run-live", `{"files":[{"path":"internal/feature/text"}],"head_subject":"commit text"}`)
	f.diff(t, "run-live", `{"repo":"other","files":[]}`)
	a, reads := f.lookup(t, r, nil)
	want := fmt.Sprintf(`{"sessions":[{"run_id":"run-live","status":"running","snapshot_at":%q}],"sample":true}`, f.now.Add(-time.Second).Format(time.RFC3339Nano))
	if string(a.Facts) != want || len(reads) != 2 || a.Cites[0].Method != protocol.MethodWorkspaceTimeline {
		t.Fatalf("path facts %s, reads %+v", a.Facts, reads)
	}
	f.recheck(t, r, reads, nil)
	f.diff(t, "run-live", `{"not_current":{}}`)
	f.recheck(t, r, reads, peer.ErrUnavailable)
	f.lookup(t, r, peer.ErrUnavailable)
	f.diff(t, "run-live", `{"files":[{"path":"internal/feature"}]}`)
	_, current := f.lookup(t, r, nil)
	f.recheck(t, r, current[:1], peer.ErrUnavailable)
	f.exec(t, "UPDATE events SET ts=? WHERE seq=(SELECT MAX(seq) FROM events)", f.now.Add(time.Minute).UnixNano())
	f.lookup(t, r, peer.ErrUnavailable)
	f.diff(t, "run-live", `{"files":[]}`)
	f.lookup(t, r, peer.ErrUnavailable)
}

func TestStatusBindsRecordedRepoRunAndNumber(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	f.run(t, "run-next", false)
	at := f.now.Add(-time.Minute)
	pr := store.RunPullRequest{RunID: "run-live", Repository: "team/demo", Number: 42, Title: "title text", State: "open", ObservedAt: at}
	if err := f.server.RecordRunPullRequest(t.Context(), &pr); err != nil {
		t.Fatal(err)
	}
	r := f.request("status", peer.Subject{Run: pr.RunID, Repository: pr.Repository, Number: pr.Number})
	a, reads := f.lookup(t, r, nil)
	want := fmt.Sprintf(`{"run_id":"run-live","repository":"team/demo","number":42,"state":"open","checked_at":%q}`, at.Format(time.RFC3339Nano))
	if string(a.Facts) != want || len(reads) != 1 || reads[0].Method != protocol.MethodRunGet {
		t.Fatalf("PR facts %s, reads %+v", a.Facts, reads)
	}
	f.recheck(t, r, reads, nil)
	for _, s := range []peer.Subject{
		{Run: "run-next", Repository: pr.Repository, Number: 42},
		{Run: "run-live", Repository: "team/other", Number: 42},
		{Run: "run-live", Repository: pr.Repository, Number: 43},
	} {
		f.lookup(t, f.request("status", s), peer.ErrUnavailable)
	}
	f.exec(t, "UPDATE run_pull_requests SET state='closed'")
	f.recheck(t, r, reads, peer.ErrUnavailable)
	f.exec(t, "UPDATE run_pull_requests SET checked_at=?", f.now.Add(time.Minute).UnixNano())
	f.lookup(t, r, peer.ErrUnavailable)
	f.exec(t, "UPDATE run_pull_requests SET checked_at=?,repo_workspace_id=?", at.UnixNano(), f.extra)
	f.lookup(t, r, peer.ErrUnavailable)
}

func TestOwnerSampleRechecksHandoffAndAccess(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	r := f.request("owner_of", peer.Subject{Run: "run-live"})
	a, reads := f.lookup(t, r, nil)
	sampled := f.now.Add(time.Millisecond)
	a, err := WithController(r, a, f.asker, sampled)
	if err != nil {
		t.Fatal(err)
	}
	if string(a.Facts) != fmt.Sprintf(`{"run_id":"run-live","owner_id":%q,"controller_id":%q}`, f.owner, f.asker) || !a.ObservedAt.Equal(sampled) {
		t.Fatalf("sample: %+v", a)
	}
	f.exec(t, "UPDATE runs SET member_id=?", f.asker)
	f.recheck(t, r, reads, peer.ErrUnavailable)
	f.lookup(t, r, peer.ErrUnavailable)
}

func TestEveryWorkReadHasAnAsker(t *testing.T) {
	f := setup(t)
	for i := range 25 {
		f.run(t, domain.RunID(fmt.Sprintf("run-%02d", i)), i < 2)
	}
	r := f.request("working_on", peer.Subject{Path: "internal"})
	_, reads := f.lookup(t, r, peer.ErrUnavailable)
	count := 0
	for _, read := range reads {
		if read.Method == protocol.MethodWorkspaceTimeline {
			count++
		}
		if read.Target == "run-00" || read.Target == "run-01" {
			t.Fatalf("scope: %+v", read)
		}
	}
	if count != 20 {
		t.Fatalf("got %d timeline reads, want 20", count)
	}
	for i := range 7 {
		f.diff(t, domain.RunID(fmt.Sprintf("run-%02d", i+2)), `{"files":[{"path":"internal/feature"}]}`)
	}
	a, _ := f.lookup(t, r, nil)
	var facts struct {
		Sessions []struct {
			Run string `json:"run_id"`
		}
	}
	if err := json.Unmarshal(a.Facts, &facts); err != nil {
		t.Fatal(err)
	}
	if len(facts.Sessions) != 5 || facts.Sessions[0].Run != "run-02" || facts.Sessions[4].Run != "run-06" {
		t.Fatalf("sample: %s", a.Facts)
	}
}

func TestWorkDeadlineLeavesNoWait(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	tx := f.tx(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a, _, err := Lookup(ctx, tx, f.request("owner_of", peer.Subject{Run: "run-live"}), nil, f.now)
	if !errors.Is(err, peer.ErrUnavailable) || len(a.Facts) != 0 {
		t.Fatalf("deadline: %+v, %v", a, err)
	}
}

func TestMayIIsAdviceOnly(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	f.lookup(t, f.request("may_i", peer.Subject{Run: "run-live"}), peer.ErrUnavailable)
}

func TestWorkRequiresPendingTypedRequest(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	r := f.request("working_on", peer.Subject{Run: "run-live"})
	for _, change := range []func(*peer.Record){
		func(v *peer.Record) { v.Binding.Turn = "" },
		func(v *peer.Record) { v.Binding.Member = v.Request.To },
		func(v *peer.Record) { v.Request.Subject.Path = "other" },
		func(v *peer.Record) { v.Request.Subject = peer.Subject{Path: "../other"} },
		func(v *peer.Record) { v.EffectiveKind = "ask_person" },
		func(v *peer.Record) { v.State = "expired" },
		func(v *peer.Record) { v.ExpiresAt = &f.now },
	} {
		next := r
		change(&next)
		if _, reads := f.lookup(t, next, peer.ErrUnavailable); len(reads) != 0 {
			t.Fatalf("work reads: %+v", reads)
		}
	}
	_, reads := f.lookup(t, r, nil)
	f.recheck(t, r, nil, peer.ErrUnavailable)
	for _, change := range []func(*peer.Read){
		func(v *peer.Read) { v.AsMember = r.Request.To },
		func(v *peer.Read) { v.Method = protocol.MethodWorkspaceTimeline },
		func(v *peer.Read) { v.Target = "run-other" },
		func(v *peer.Read) { v.Version = "other" },
	} {
		next := reads[0]
		change(&next)
		f.recheck(t, r, []peer.Read{next}, peer.ErrUnavailable)
	}
}

func TestWorkEmptyReadNamesOnlyWorkspace(t *testing.T) {
	f := setup(t)
	f.run(t, "run-first", true)
	for _, kind := range []string{"working_on", "owner_of"} {
		r := f.request(kind, peer.Subject{Run: "run-first"})
		_, reads := f.lookup(t, r, peer.ErrUnavailable)
		if len(reads) != 1 || reads[0].Target != string(f.ws) {
			t.Fatalf("empty read: %+v", reads)
		}
		f.recheck(t, r, reads, nil)
		r.Request.Subject.Run = "run-none"
		_, unknown := f.lookup(t, r, peer.ErrUnavailable)
		if !reflect.DeepEqual(reads, unknown) {
			t.Fatalf("empty reads: %+v, %+v", reads, unknown)
		}
	}
}

func TestStatusMatchesMixedCaseRepository(t *testing.T) {
	f := setup(t)
	f.run(t, "run-live", false)
	pr := store.RunPullRequest{RunID: "run-live", Repository: "team/demo", Number: 42, State: "open", ObservedAt: f.now}
	if err := f.server.RecordRunPullRequest(t.Context(), &pr); err != nil {
		t.Fatal(err)
	}
	r := f.request("status", peer.Subject{Run: pr.RunID, Repository: "Team/Demo", Number: pr.Number})
	a, reads := f.lookup(t, r, nil)
	var got pullRequest
	if err := json.Unmarshal(a.Facts, &got); err != nil || got.Repository != pr.Repository || got.Number != pr.Number {
		t.Fatalf("recorded PR %s, %v", a.Facts, err)
	}
	f.recheck(t, r, reads, nil)
}
