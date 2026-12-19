package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

func newPeerMemory(t *testing.T) *peerPolicyFixture {
	t.Helper()
	f := newPeerPolicyFixture(t)
	f.DB.SetAssistantMemory(true)
	f.enroll(t)
	f.r.Kind, f.r.Subject = "preference", peer.Subject{}
	f.now = time.Now().UTC()
	f.Check = func(ctx context.Context, tx *sql.Tx, _ peer.Binding, p peer.Record, _, _ permissions.Actor, reads []peer.Read) error {
		if len(reads) == 0 && p.State == "pending" {
			_, err := f.policy.Decide(ctx, tx, p.Binding, p.Request)
			return err
		}
		return f.policy.Recheck(ctx, tx, p, reads, f.Now())
	}
	return f
}

func (f *peerPolicyFixture) share(t *testing.T, w memstore.Write) memstore.Entry {
	t.Helper()
	w.WorkspaceID = f.r.Workspace
	e := mustPut(t, f.DB, f.r.To, w)
	if e.State == memstore.StateQuarantined {
		var err error
		e, err = f.DB.KeepQuarantined(t.Context(), f.r.To, e.ID, e.Version, string(f.bDevice.ID))
		if err != nil {
			t.Fatal(err)
		}
	}
	e, err := f.DB.SetMemoryShare(t.Context(), f.r.To, e.ID, memstore.ShareShareable, e.Version, string(f.bDevice.ID))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (f *peerPolicyFixture) lookup(t *testing.T, id string, want ...string) (peer.Answer, []peer.Read) {
	t.Helper()
	var answer peer.Answer
	var reads []peer.Read
	err := f.Snapshot(t.Context(), f.b, id, func(tx *sql.Tx, p peer.Record) error {
		var err error
		answer, reads, err = f.policy.Lookup(t.Context(), tx, p, f.Now())
		return err
	})
	var got []string
	for _, c := range answer.Cites {
		got = append(got, c.Target)
	}
	if len(want) == 0 {
		if !errors.Is(err, peer.ErrUnavailable) || len(answer.Facts) != 0 || len(got) != 0 {
			t.Fatalf("lookup = %+v, %v, want unavailable", answer, err)
		}
	} else if err != nil || !slices.Equal(got, want) {
		t.Fatalf("lookup = %v, %v, want %v", got, err, want)
	}
	return answer, reads
}

func TestWholeQuoteAndPreviewMatch(t *testing.T) {
	f := newPeerMemory(t)
	ctx := t.Context()
	w := personWrite(memstore.KindContext, f.r.Topic, "<review>\nUse the queue.")
	w.SourceRef, w.Reason, w.ReasonBy = "ref-1", "reason-1", memstore.ByPerson
	w.Trust, w.WrittenBy = memstore.LevelOutside, memstore.ByAssistant
	e := f.share(t, w)
	large := f.share(t, personWrite(memstore.KindProcedure, f.r.Topic, strings.Repeat("&", 700)))
	preview, err := f.policy.PreviewMemory(ctx, f.bDevice, f.r.Workspace, e.ID, e.Version)
	v := strconv.Itoa(e.Version)
	want := peer.Quote{ID: e.ID, Version: v, Body: e.Body, UpdatedAt: e.UpdatedAt, SourceKind: e.SourceKind, WrittenBy: e.WrittenBy, Trust: "outside"}
	if err != nil || preview == nil || *preview != want {
		t.Fatalf("preview = %+v, %v, want %+v", preview, err, want)
	}
	if q, readErr := f.policy.PreviewMemory(ctx, f.bDevice, f.r.Workspace, large.ID, large.Version); q != nil || readErr != nil {
		t.Fatalf("large preview = %+v, %v", q, readErr)
	}
	f.count(t, "peer_request", 0)
	f.count(t, "peer_read", 0)
	id := f.reserve(t)
	a, reads := f.lookup(t, id, e.ID)
	raw, err := json.Marshal(struct {
		Quotes []peer.Quote `json:"quotes"`
	}{[]peer.Quote{*preview}})
	if err != nil || string(a.Facts) != string(raw) || strings.Contains(string(raw), "ref-1") || strings.Contains(string(raw), "reason-1") {
		t.Fatalf("facts = %s, %v, want %s", a.Facts, err, raw)
	}
	wantReads := []peer.Read{
		{Method: "assistant.memory.shared", Target: string(f.r.Workspace), AsMember: f.b.Member, At: f.now},
		{Method: "memory.search", Target: string(f.r.Workspace), AsMember: f.b.Member, At: f.now},
		{Method: "assistant.memory.shared", Target: e.ID, Version: v, AsMember: f.b.Member, At: f.now},
	}
	if !slices.Equal(reads, wantReads) {
		t.Fatalf("reads = %+v, want %+v", reads, wantReads)
	}
	if err := f.Finish(ctx, f.b, id, reads, &a); err != nil {
		t.Fatal(err)
	}
	if r, err := f.Result(ctx, f.b, id); err != nil || r.Answer == nil || string(r.Answer.Facts) != string(a.Facts) {
		t.Fatalf("receipt = %+v, %v", r, err)
	}
}

func TestPeerPreviewOwnerVersion(t *testing.T) {
	f := newPeerMemory(t)
	ctx, ws := t.Context(), f.r.Workspace
	e := f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
	for _, tc := range []struct {
		device  peer.Device
		version int
	}{{f.a, e.Version}, {f.bDevice, e.Version - 1}, {f.bDevice, 0}, {peer.Device{Member: f.r.To, ID: f.a.ID}, e.Version}} {
		if q, err := f.policy.PreviewMemory(ctx, tc.device, ws, e.ID, tc.version); q != nil || err != nil && !errors.Is(err, peer.ErrUnavailable) {
			t.Fatalf("preview = %+v, %v", q, err)
		}
	}
	f.signed[f.r.To] = false
	if q, err := f.policy.PreviewMemory(ctx, f.bDevice, ws, e.ID, e.Version); q != nil || !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("signed-out preview = %+v, %v", q, err)
	}
	f.signed[f.r.To] = true
	if err := f.DB.RevokeDevice(ctx, f.bDevice.ID, domain.DeviceApproved); err != nil {
		t.Fatal(err)
	}
	if q, err := f.policy.PreviewMemory(ctx, f.bDevice, ws, e.ID, e.Version); q != nil || !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("revoked preview = %+v, %v", q, err)
	}
}

func TestPeerQuoteRechecksEditBeforePublication(t *testing.T) {
	f := newPeerMemory(t)
	ctx := t.Context()
	e := f.share(t, personWrite(memstore.KindProcedure, f.r.Topic, "Queue"))
	id := f.reserve(t)
	a, reads := f.lookup(t, id, e.ID)
	_, next, err := f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{Body: ptr("New text"), ChangedBy: memstore.ByPerson, Device: string(f.bDevice.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if q, err := f.policy.PreviewMemory(ctx, f.bDevice, f.r.Workspace, e.ID, next.Version); q != nil || err != nil {
		t.Fatalf("edited preview = %+v, %v", q, err)
	}
	f.lookup(t, id)
	if err := f.Finish(ctx, f.b, id, reads, &a); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_read", len(reads))
	f.count(t, "peer_answer", 0)
}

func TestPeerSharedWorkspaceMatrix(t *testing.T) {
	for _, rule := range []string{"memory", "asker memory", "owner memory", "asker temporary", "owner temporary", "asker access", "owner access", "asker signed out", "owner signed out", "mute", "ask", "workspace"} {
		t.Run(rule, func(t *testing.T) {
			f := newPeerMemory(t)
			ctx, ws := t.Context(), f.r.Workspace
			f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
			id := f.reserve(t)
			var p peer.Record
			if err := f.Snapshot(ctx, f.b, id, func(_ *sql.Tx, rec peer.Record) error { p = rec; return nil }); err != nil {
				t.Fatal(err)
			}
			member := f.b.Member
			if strings.HasPrefix(rule, "owner") {
				member = f.r.To
			}
			var err error
			switch rule {
			case "memory":
				f.DB.SetAssistantMemory(false)
			case "asker memory", "owner memory":
				err = f.DB.PutAssistantSettings(ctx, member, AssistantSettings{PreferencesEnabled: false})
			case "asker temporary", "owner temporary":
				err = f.DB.SetAssistantTemporary(ctx, member, true)
			case "asker access", "owner access":
				err = f.DB.RevokeWorkspaceGrant(ctx, ws, member, "")
			case "asker signed out", "owner signed out":
				f.signed[member] = false
			case "mute":
				err = f.policy.SetMute(ctx, f.bDevice, ws, f.b.Member, 0, true)
			case "ask":
				err = f.policy.SetMember(ctx, f.bDevice, ws, 1, "ask", false)
			case "workspace":
				err = f.policy.SetWorkspace(ctx, f.admin, ws, 0, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			err = f.DB.inTx(ctx, func(tx *sql.Tx) error {
				a, reads, readErr := f.policy.Lookup(ctx, tx, p, f.Now())
				if len(reads) != 0 || len(a.Facts) != 0 || !errors.Is(readErr, peer.ErrUnavailable) {
					t.Fatalf("lookup = %+v, %+v, %v, want unavailable before reads", a, reads, readErr)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTeamQuoteRequiresBothReaders(t *testing.T) {
	f := newPeerMemory(t)
	ctx, ws := t.Context(), f.r.Workspace
	extra := &domain.Workspace{Name: "extra"}
	if err := f.DB.CreateWorkspace(ctx, extra); err != nil {
		t.Fatal(err)
	}
	run := mustCreateRun(t, f.DB, ws, f.r.To, domain.RunRunning)
	if err := f.DB.SetRunRepos(ctx, run.ID, []domain.RunRepo{{WorkspaceID: extra.ID}}); err != nil {
		t.Fatal(err)
	}
	note := mustAddNote(t, f.DB, &Memory{WorkspaceID: ws, AuthorID: f.r.To, Kind: MemoryConvention, Body: "Queue work", RunID: run.ID, Files: []string{"team.txt"}, SourceRef: "ref-2"})
	id := f.reserve(t)
	for _, member := range []domain.MemberID{f.b.Member, f.r.To} {
		_, reads := f.lookup(t, id)
		if len(reads) != 2 || reads[0].Version != "" || reads[1].Version != "" {
			t.Fatalf("search observations = %+v", reads)
		}
		if err := f.DB.GrantWorkspace(ctx, extra.ID, member, ""); err != nil {
			t.Fatal(err)
		}
	}
	a, reads := f.lookup(t, id, note.ID)
	v := strconv.FormatInt(note.UpdatedAt.UnixNano(), 10)
	if len(reads) != 3 || reads[2].Method != "memory.search" || reads[2].Version != v || reads[2].AsMember != f.b.Member ||
		!strings.Contains(string(a.Facts), "Queue work") || strings.Contains(string(a.Facts), "team.txt") ||
		strings.Contains(string(a.Facts), "ref-2") || strings.Contains(string(a.Facts), string(run.ID)) {
		t.Fatalf("team facts = %s, reads = %+v", a.Facts, reads)
	}
	if err := f.Finish(ctx, f.b, id, reads, &a); err != nil {
		t.Fatal(err)
	}
	if r, err := f.Result(ctx, f.b, id); err != nil || r.Answer == nil {
		t.Fatalf("answer = %+v, %v", r, err)
	}
	if err := f.DB.RevokeWorkspaceGrant(ctx, extra.ID, f.b.Member, ""); err != nil {
		t.Fatal(err)
	}
	if r, err := f.Result(ctx, f.b, id); err != nil || r.State != "unavailable" || r.Answer != nil {
		t.Fatalf("replay = %+v, %v", r, err)
	}
}

func TestPeerQuoteFilterBeforeLimit(t *testing.T) {
	f := newPeerMemory(t)
	f.r.Subject.Path = "src/build.go"
	ws := f.r.Workspace
	var ids []string
	for i := range 6 {
		n := mustAddNote(t, f.DB, &Memory{WorkspaceID: ws, AuthorID: f.r.To, Kind: MemoryPreference, Source: MemoryFromMember, Body: fmt.Sprintf("Build preference %d", i), Files: []string{"src/build.go"}, CreatedAt: f.now.Add(-time.Minute)})
		ids = append(ids, n.ID)
	}
	slices.Sort(ids)
	for i := range 6 {
		mustAddNote(t, f.DB, &Memory{WorkspaceID: ws, AuthorID: f.r.To, Scope: MemoryScopeMember, Kind: MemoryPreference, Body: fmt.Sprintf("Queue personal %d", i)})
	}
	mustAddNote(t, f.DB, &Memory{WorkspaceID: ws, AuthorID: f.b.Member, Kind: MemoryPreference, Body: "Queue asker"})
	mustAddNote(t, f.DB, &Memory{WorkspaceID: ws, AuthorID: f.r.To, Kind: MemoryDecision, Body: "Queue decision"})
	mustAddNote(t, f.DB, &Memory{WorkspaceID: ws, AuthorID: f.r.To, Kind: MemoryConvention, Body: "Build", Files: []string{"src/build.go.bak"}})
	mustPut(t, f.DB, f.r.To, personWrite(memstore.KindContext, f.r.Topic, "Mine"))
	f.share(t, personWrite(memstore.KindLesson, f.r.Topic, "Lesson"))
	f.share(t, personWrite(memstore.KindProcedure, f.r.Topic+"-other", "Procedure"))
	a, _ := f.lookup(t, f.reserve(t), ids[:5]...)
	if len(a.Facts) > 4096 || strings.Count(string(a.Facts), "Build preference") != 5 {
		t.Fatalf("facts = %s", a.Facts)
	}
}

func TestPeerSharedSessionSubject(t *testing.T) {
	f := newPeerMemory(t)
	ctx, ws := t.Context(), f.r.Workspace
	run := mustCreateRun(t, f.DB, ws, f.r.To, domain.RunRunning)
	f.r.Subject.Run = run.ID
	w := personWrite(memstore.KindProcedure, "build", "Build together")
	w.SourceKind, w.SourceRef = memstore.SourceSession, string(run.ID)
	e := f.share(t, w)
	id := f.reserve(t)
	a, reads := f.lookup(t, id, e.ID)
	if err := f.DB.SetRunRepos(ctx, run.ID, []domain.RunRepo{{WorkspaceID: "other"}}); err != nil {
		t.Fatal(err)
	}
	f.lookup(t, id)
	if err := f.Finish(ctx, f.b, id, reads, &a); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_answer", 0)
}

func TestPeerSharedEntryKinds(t *testing.T) {
	for _, kind := range []string{"decision", "why", "prefers", "doing"} {
		t.Run(kind, func(t *testing.T) {
			f := newPeerMemory(t)
			f.r.Kind = kind
			w := personWrite(memstore.KindDecision, f.r.Topic, "Queue decision")
			w.WrittenBy, w.Trust = memstore.ByServer, memstore.LevelServer
			e := f.share(t, w)
			f.share(t, personWrite(memstore.KindRule, f.r.Topic, "Rule"))
			mustAddNote(t, f.DB, &Memory{WorkspaceID: f.r.Workspace, AuthorID: f.r.To, Kind: MemoryConvention, Body: "Queue convention"})
			a, reads := f.lookup(t, f.reserve(t), e.ID)
			want := 2
			if kind == "decision" {
				want++
			}
			if len(reads) != want || !strings.Contains(string(a.Facts), `"trust":"team"`) {
				t.Fatalf("facts = %s, reads = %+v", a.Facts, reads)
			}
		})
	}
}

func TestPeerSharedSearchObservations(t *testing.T) {
	f := newPeerMemory(t)
	ctx, ws := t.Context(), f.r.Workspace
	run := mustCreateRun(t, f.DB, ws, f.r.To, domain.RunCompleted)
	w := personWrite(memstore.KindContext, f.r.Topic, "For the session")
	w.UntilEvent = &memstore.UntilEvent{Kind: memstore.UntilSessionEnded, RunID: run.ID}
	e := f.share(t, w)
	w = personWrite(memstore.KindProcedure, f.r.Topic, "For the day")
	w.UntilAt = f.now.Add(time.Hour)
	f.share(t, w)
	f.now = f.now.Add(time.Hour)
	if q, err := f.policy.PreviewMemory(ctx, f.bDevice, ws, e.ID, e.Version); q != nil || err != nil {
		t.Fatalf("ended preview = %+v, %v", q, err)
	}
	id := f.reserve(t)
	_, reads := f.lookup(t, id)
	if len(reads) != 2 || reads[0].Method != "assistant.memory.shared" || reads[1].Method != "memory.search" {
		t.Fatalf("read observations = %+v", reads)
	}
	if err := f.Finish(ctx, f.b, id, reads, nil); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_read", 2)
	f.count(t, "peer_answer", 0)
}

func TestPeerRecheckEverySharedInput(t *testing.T) {
	f := newPeerMemory(t)
	ctx := t.Context()
	note := mustAddNote(t, f.DB, &Memory{WorkspaceID: f.r.Workspace, AuthorID: f.r.To, Kind: MemoryPreference, Body: "Queue preference", CreatedAt: f.now.Add(-time.Minute)})
	e := f.share(t, personWrite(memstore.KindProcedure, f.r.Topic, "Queue carefully"))
	id := f.reserve(t)
	a, reads := f.lookup(t, id, e.ID, note.ID)
	a.Cites = a.Cites[:1]
	if _, err := f.DB.db.ExecContext(ctx, `UPDATE memory SET updated_at=updated_at+1 WHERE id=?`, note.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.Finish(ctx, f.b, id, reads, &a); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_answer", 0)
	f.count(t, "peer_read", len(reads))
}

func TestSharedReadDeadlineReturnsUnavailable(t *testing.T) {
	f := newPeerMemory(t)
	ctx := t.Context()
	f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
	id := f.reserve(t)
	err := f.Snapshot(ctx, f.b, id, func(tx *sql.Tx, p peer.Record) error {
		a, reads, err := f.policy.Lookup(ctx, tx, p, *p.ExpiresAt)
		if len(a.Facts) != 0 || len(reads) != 0 || !errors.Is(err, peer.ErrUnavailable) {
			t.Fatalf("expired lookup = %s, %+v, %v", a.Facts, reads, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPeerSharedScopeRequiresOwnerShare(t *testing.T) {
	f := newPeerMemory(t)
	ctx, ws := t.Context(), f.r.Workspace
	e := f.share(t, personWrite(memstore.KindProcedure, f.r.Topic, "Queue"))
	other := &domain.Workspace{Name: "build"}
	if err := f.DB.CreateWorkspace(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, d := range []peer.Device{f.a, f.bDevice} {
		if err := f.DB.GrantWorkspace(ctx, other.ID, d.Member, ""); err != nil {
			t.Fatal(err)
		}
		if err := f.policy.Enroll(ctx, d, other.ID); err != nil {
			t.Fatal(err)
		}
	}
	f.r.Workspace = other.ID
	id := f.reserve(t)
	f.lookup(t, id)
	_, moved, err := f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{WorkspaceID: &other.ID, ChangedBy: memstore.ByPerson, Device: string(f.bDevice.ID)})
	if err != nil {
		t.Fatal(err)
	}
	f.lookup(t, id)
	shared, err := f.DB.SetMemoryShare(ctx, f.r.To, e.ID, memstore.ShareShareable, moved.Version, string(f.bDevice.ID))
	if err != nil {
		t.Fatal(err)
	}
	f.lookup(t, id, e.ID)
	if q, err := f.policy.PreviewMemory(ctx, f.bDevice, ws, e.ID, shared.Version); q != nil || err != nil {
		t.Fatalf("preview in original workspace = %+v, %v", q, err)
	}
}

func TestPeerPreviewEndEventUsesOwnerSession(t *testing.T) {
	f := newPeerMemory(t)
	ctx, ws := t.Context(), f.r.Workspace
	run := mustCreateRun(t, f.DB, ws, f.b.Member, domain.RunRunning)
	w := personWrite(memstore.KindProcedure, f.r.Topic, "Queue")
	w.UntilEvent = &memstore.UntilEvent{Kind: memstore.UntilSessionEnded, RunID: run.ID}
	e := f.share(t, w)
	if q, err := f.policy.PreviewMemory(ctx, f.bDevice, ws, e.ID, e.Version); q != nil || err != nil {
		t.Fatalf("preview = %+v, %v", q, err)
	}
	f.lookup(t, f.reserve(t))
}

func TestPeerSharedSessionAndPullRequest(t *testing.T) {
	for _, owner := range []bool{false, true} {
		f := newPeerMemory(t)
		ctx := t.Context()
		member := f.b.Member
		if owner {
			member = f.r.To
		}
		run := mustCreateRun(t, f.DB, f.r.Workspace, member, domain.RunRunning)
		f.r.Subject = peer.Subject{Run: run.ID, Repository: "demo/api", Number: 15}
		e := f.share(t, personWrite(memstore.KindProcedure, f.r.Topic, "Queue"))
		id := f.reserve(t)
		f.lookup(t, id)
		for _, n := range []int{14, 15} {
			err := f.DB.RecordRunPullRequest(ctx, &RunPullRequest{RunID: run.ID, Repository: "demo/api", Number: n, State: "open", ObservedAt: f.now})
			if err != nil {
				t.Fatal(err)
			}
			if owner && n == 15 {
				f.lookup(t, id, e.ID)
			} else {
				f.lookup(t, id)
			}
		}
	}
}

func TestPeerSharedReplayRechecksVersion(t *testing.T) {
	f := newPeerMemory(t)
	ctx := t.Context()
	w := personWrite(memstore.KindProcedure, f.r.Topic, "Queue")
	w.UntilAt = f.now.Add(time.Minute)
	e := f.share(t, w)
	id := f.reserve(t)
	answer, reads := f.lookup(t, id, e.ID)
	if err := f.Finish(ctx, f.b, id, reads, &answer); err != nil {
		t.Fatal(err)
	}
	mustAddNote(t, f.DB, &Memory{WorkspaceID: f.r.Workspace, AuthorID: f.r.To, Kind: MemoryPreference, Body: "Queue note"})
	f.r.Key = "new"
	hit, fresh, err := f.Reserve(ctx, f.b, f.r)
	if err != nil || fresh || hit.Answer == nil || string(hit.Answer.Facts) != string(answer.Facts) {
		t.Fatalf("reuse = %+v, %v, %v", hit, fresh, err)
	}
	f.now = f.now.Add(time.Minute)
	for _, request := range []string{hit.ID, id} {
		r, err := f.Result(ctx, f.b, request)
		if err != nil || r.Answer != nil || r.State != "unavailable" {
			t.Fatalf("expired result = %+v, %v", r, err)
		}
	}
}
