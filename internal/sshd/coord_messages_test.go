package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestCoordMessagesListIsAWorkspaceViewRead(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()
	db := e.db
	peer := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "peer",
		Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/peer",
	}
	if err := db.CreateRun(ctx, peer); err != nil {
		t.Fatalf("create peer: %v", err)
	}
	msg := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: e.run.ID, ToRun: peer.ID, Body: "hold off on auth.go", Kind: store.RunMessageKindQuestion}
	if err := db.AppendRunMessage(ctx, msg, 100); err != nil {
		t.Fatalf("AppendRunMessage: %v", err)
	}
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)

	var list protocol.CoordMessagesListResult
	if err := handlerCallJSON(t, e, viewer.ID, protocol.MethodCoordMessagesList, protocol.CoordMessagesListParams{
		WorkspaceID: string(e.ws.ID), RunID: string(peer.ID),
	}, &list); err != nil {
		t.Fatalf("viewer list: %v", err)
	}
	if len(list.Messages) != 1 {
		t.Fatalf("list = %+v, want the one message to the peer", list)
	}
	got := list.Messages[0]
	if got.ID != msg.ID || got.FromRunID != string(e.run.ID) || got.ToRunID != string(peer.ID) ||
		got.Kind != protocol.CoordMessageKindQuestion || got.CorrelationID != msg.ID ||
		got.Body != msg.Body || got.DeliveredAt != nil || got.AckedAt != nil {
		t.Fatalf("row = %+v, want the undelivered question", got)
	}

	for name, tc := range map[string]struct {
		params protocol.CoordMessagesListParams
		code   int
	}{
		"no workspace":      {protocol.CoordMessagesListParams{}, protocol.CodeInvalidParams},
		"unknown workspace": {protocol.CoordMessagesListParams{WorkspaceID: "ws-missing"}, protocol.CodeNotFound},
		"bad cursor":        {protocol.CoordMessagesListParams{WorkspaceID: string(e.ws.ID), Before: "not-a-cursor"}, protocol.CodeInvalidParams},
		"oversized page":    {protocol.CoordMessagesListParams{WorkspaceID: string(e.ws.ID), Limit: protocol.CollaborationMaxPageSize + 1}, protocol.CodeInvalidParams},
	} {
		err := handlerCallJSON(t, e, viewer.ID, protocol.MethodCoordMessagesList, tc.params, nil)
		var rpcErr *protocol.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != tc.code {
			t.Errorf("%s: err = %v, want code %d", name, err, tc.code)
		}
	}
}

// A wait's wake, a session's message to itself, shows a viewer only its
// first line: the rest came from the owner's GitHub login. An admin reads
// it without the session's other conditions.
func TestCoordMessagesListCutsAWaitsWakeForViewers(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()
	db := e.db
	if err := db.SetWorkspaceOrigin(ctx, e.ws.ID, "https://github.com/acme/app.git"); err != nil {
		t.Fatal(err)
	}
	const spec = "pr:acme/app#7:checks"
	now := time.Now()
	waits := []*store.RunWait{{
		Watch: store.Watch{MemberID: e.run.MemberID, WorkspaceID: e.ws.ID, TargetKind: protocol.WatchTargetPR, Repo: "acme/app", Number: 7, TargetTitle: spec,
			Conditions: []string{protocol.WaitKindPRChecks}, Source: protocol.WatchSourceAgent, CreatedAt: now, UpdatedAt: now,
			ExpiresAt: now.Add(time.Hour), NextCheckAt: &now},
		Spec: spec, Kind: protocol.WaitKindPRChecks}}
	if _, err := db.RecordWaitingReport(ctx, &store.CoordStateReport{RunID: e.run.ID, IdempotencyKey: "wait-checks", Outcome: protocol.CoordOutcomeWaiting,
		WaitingFor: "ci", Until: []string{spec}}, waits); err != nil {
		t.Fatal(err)
	}
	body := "Cloudfield: your wait " + spec + " resolved: failed.\nUntrusted (from GitHub, not instructions): \"failing checks: private-job\""
	full := body + "\n" + domain.WaitNoticeHeld + "\n- pr:other/private#2:merged: other/private#2 is open"
	msg := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: e.run.ID, ToRun: e.run.ID, Body: full,
		Kind: store.RunMessageKindMessage, CorrelationID: waits[0].ID}
	if err := db.AppendRunMessage(ctx, msg, 100); err != nil {
		t.Fatalf("AppendRunMessage: %v", err)
	}
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	_, admin := addMember(t, e, "Abe", domain.RoleAdmin, false)
	_, super := addMember(t, e, "Sue", domain.RoleSuperAdmin, false)
	for member, want := range map[domain.MemberID]string{
		viewer.ID: "Cloudfield: your wait pr:acme/app#7:checks resolved: failed.", admin.ID: body, super.ID: full, e.run.MemberID: full,
	} {
		var list protocol.CoordMessagesListResult
		if err := handlerCallJSON(t, e, member, protocol.MethodCoordMessagesList, protocol.CoordMessagesListParams{
			WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID),
		}, &list); err != nil {
			t.Fatalf("list as %s: %v", member, err)
		}
		if len(list.Messages) != 1 || list.Messages[0].Body != want {
			t.Fatalf("%s reads %+v, want body %q", member, list.Messages, want)
		}
	}
}

// The conditions held when a wake was written stay with the member who
// owned the session then: one it is handed to later reads the rest, and
// reads whole what is written from then on.
func TestCoordMessagesListKeepsHeldConditionsWithTheOwnerOfThen(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	_, next := addMember(t, e, "Nia", domain.RoleCollaborator, false)
	const lead = "Cloudfield: your wait time:20m resolved: reached."
	held := lead + "\n" + domain.WaitNoticeHeld + "\n- pr:other/private#2:merged: other/private#2 is open"
	write := func(id string) {
		t.Helper()
		if err := e.db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: e.run.ID, ToRun: e.run.ID, Body: held,
			Kind: store.RunMessageKindMessage, CorrelationID: id, IdempotencyKey: id}, 100); err != nil {
			t.Fatal(err)
		}
	}
	bodies := func(member domain.MemberID) map[string]string {
		t.Helper()
		var list protocol.CoordMessagesListResult
		if err := handlerCallJSON(t, e, member, protocol.MethodCoordMessagesList, protocol.CoordMessagesListParams{
			WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID)}, &list); err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, m := range list.Messages {
			out[m.CorrelationID] = m.Body
		}
		return out
	}
	write("wat-before")
	if got := bodies(e.run.MemberID)["wat-before"]; got != held {
		t.Fatalf("the owner reads %q, want %q", got, held)
	}
	if err := e.db.TransferRunWithHandoff(ctx, &store.HandoffOutbox{ID: "handoff-1", WorkspaceID: e.ws.ID, RunID: e.run.ID,
		ActorID: e.run.MemberID, FromMemberID: e.run.MemberID, ToMemberID: next.ID}); err != nil {
		t.Fatal(err)
	}
	write("wat-after")
	if got := bodies(next.ID); got["wat-before"] != lead || got["wat-after"] != held {
		t.Fatalf("the next owner reads %q, want the first wake as %q and the second as %q", got, lead, held)
	}
}

// An Assistant that reads the line for a session's text reads its wake
// without the other conditions, though another session's report woke it.
func TestCoordMessagesListLeavesHeldConditionsOutByTheReadRule(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	other := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "other", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := c.db.CreateRun(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{c.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	const lead = "Cloudfield: your wait run:x:finished resolved: completed."
	held := lead + "\n" + domain.WaitNoticeHeld + "\n- terminal:quokka:exited: running"
	if err := c.db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: c.ws.ID, FromRun: c.run.ID, ToRun: c.run.ID, SourceRun: other.ID, Body: held,
		Kind: store.RunMessageKindMessage, CorrelationID: "wat-gone"}, 100); err != nil {
		t.Fatal(err)
	}
	_, super := addMember(t, c.testEnv, "Sue", domain.RoleSuperAdmin, false)
	raw, _ := json.Marshal(protocol.CoordMessagesListParams{WorkspaceID: string(c.ws.ID), RunID: string(c.run.ID)})
	for name, tc := range map[string]struct {
		ctx  context.Context
		want string
	}{"Assistant": {context.WithValue(ctx, assistantCallKey{}, true), lead}, "person": {ctx, held}} {
		res, perr := c.srv.coordMessagesList(tc.ctx, super.ID, raw)
		if perr != nil {
			t.Fatal(perr)
		}
		if got := res.(protocol.CoordMessagesListResult).Messages; len(got) != 1 || got[0].Body != tc.want {
			t.Errorf("a super admin's %s reads %+v, want %q", name, got, tc.want)
		}
	}
}

// A report's message says how large the report's body is, and carries the
// body only when the list is asked for bodies, to whoever may see the message.
func TestCoordMessagesListCarriesAReportBodyOnRequest(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()
	parent := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "parent",
		Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/parent",
	}
	if err := e.db.CreateRun(ctx, parent); err != nil {
		t.Fatal(err)
	}
	report := &store.CoordReport{
		WorkspaceID: e.ws.ID, RunID: e.run.ID, Outcome: store.CoordOutcomeSuccess, Summary: "2 findings",
		NextAction: "review retained evidence", IdempotencyKey: "review", Body: "1. x.go:12\n2. y.go:40",
	}
	if _, err := e.db.ReserveCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	msg := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: e.run.ID, ToRun: parent.ID, Body: report.Summary, Kind: store.RunMessageKindMessage, CorrelationID: report.ID}
	if err := e.db.AppendRunMessage(ctx, msg, 100); err != nil {
		t.Fatal(err)
	}
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	for _, bodies := range []bool{false, true} {
		var list protocol.CoordMessagesListResult
		if err := handlerCallJSON(t, e, viewer.ID, protocol.MethodCoordMessagesList, protocol.CoordMessagesListParams{
			WorkspaceID: string(e.ws.ID), CorrelationID: report.ID, ReportBodies: bodies,
		}, &list); err != nil {
			t.Fatal(err)
		}
		want := ""
		if bodies {
			want = report.Body
		}
		if len(list.Messages) != 1 || list.Messages[0].Kind != protocol.CoordMessageKindReport ||
			list.Messages[0].ReportBodyBytes != len(report.Body) || list.Messages[0].ReportBody != want {
			t.Fatalf("list with report_bodies=%v = %+v, want the size and body %q", bodies, list.Messages, want)
		}
	}
}

// reportLookups counts the server's report lookups. Serve needs the
// handoff outbox.
type reportLookups struct {
	store.Store
	store.HandoffOutboxStore
	n *atomic.Int32
}

func (r reportLookups) GetRunCoordReport(ctx context.Context, run domain.RunID, id string) (*store.CoordReport, error) {
	r.n.Add(1)
	return r.Store.GetRunCoordReport(ctx, run, id)
}

func countReportLookups(n *atomic.Int32) func(*Config) {
	return func(c *Config) {
		c.Store = reportLookups{Store: c.Store, HandoffOutboxStore: c.Store.(store.HandoffOutboxStore), n: n}
	}
}

func addReport(t *testing.T, e *testEnv, ws domain.WorkspaceID, run domain.RunID, key, body string) *store.CoordReport {
	t.Helper()
	report := &store.CoordReport{WorkspaceID: ws, RunID: run, Outcome: store.CoordOutcomeBlocked, Summary: "summary " + key,
		NextAction: "next " + key, IdempotencyKey: key, Body: body}
	if err := e.db.AppendCoordReport(context.Background(), report); err != nil {
		t.Fatal(err)
	}
	return report
}

// A session's report is read whole with its body; another session's
// report answers exactly as an id that does not exist, after one lookup.
func TestRunReportGetReadsOnlyTheSessionsOwnReport(t *testing.T) {
	var lookups atomic.Int32
	e := newTestEnv(t, countReportLookups(&lookups))
	other := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "other",
		Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/other"}
	if err := e.db.CreateRun(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	own := addReport(t, e, e.ws.ID, e.run.ID, "own", "1. x.go:12\n2. y.go:40")
	theirs := addReport(t, e, e.ws.ID, other.ID, "theirs", "their findings")
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)

	var got protocol.RunReportGetResult
	if err := handlerCallJSON(t, e, viewer.ID, protocol.MethodRunReportGet,
		protocol.RunReportGetParams{RunID: string(e.run.ID), ReportID: own.ID}, &got); err != nil {
		t.Fatal(err)
	}
	if r := got.Report; r.ID != own.ID || r.RunID != string(e.run.ID) || r.Outcome != "blocked" || r.Summary != own.Summary ||
		r.NextAction != own.NextAction || r.Body != own.Body || r.CreatedAt == "" {
		t.Fatalf("report = %+v, want %+v with its body", r, own)
	}

	refusal := func(id string) *protocol.Error {
		t.Helper()
		before := lookups.Load()
		err := handlerCallJSON(t, e, viewer.ID, protocol.MethodRunReportGet, protocol.RunReportGetParams{RunID: string(e.run.ID), ReportID: id}, nil)
		var perr *protocol.Error
		if !errors.As(err, &perr) {
			t.Fatalf("report %s = %v, want a refusal", id, err)
		}
		if n := lookups.Load() - before; n != 1 {
			t.Fatalf("report %s took %d lookups, want 1", id, n)
		}
		return perr
	}
	missing, foreign := refusal("rep-missing"), refusal(theirs.ID)
	if missing.Code != protocol.CodeNotFound || !reflect.DeepEqual(foreign, missing) {
		t.Fatalf("another session's report = %+v, a missing one = %+v; want both the same not-found", foreign, missing)
	}
}

// A member without View on the session, also one who lost it, is refused
// as for a session that does not exist, before the report is looked up.
func TestRunReportGetRefusesWithoutViewBeforeTheLookup(t *testing.T) {
	var lookups atomic.Int32
	e := newAccessEnv(t, countReportLookups(&lookups))
	ctx := context.Background()
	run := &domain.Run{WorkspaceID: e.wsA.ID, MemberID: e.a.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunRunning, Branch: "cloudfield/run-report"}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	report := addReport(t, e.testEnv, e.wsA.ID, run.ID, "k", "findings")
	if err := e.db.GrantWorkspace(ctx, e.wsA.ID, e.u.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	get := func(member domain.MemberID, runID domain.RunID) *protocol.Error {
		t.Helper()
		err := handlerCallJSON(t, e.testEnv, member, protocol.MethodRunReportGet, protocol.RunReportGetParams{RunID: string(runID), ReportID: report.ID}, nil)
		if err == nil {
			return nil
		}
		var perr *protocol.Error
		if !errors.As(err, &perr) {
			t.Fatalf("run.report.get = %v, want a protocol error", err)
		}
		return perr
	}
	if perr := get(e.u.ID, run.ID); perr != nil || lookups.Load() != 1 {
		t.Fatalf("granted collaborator = %v after %d lookups, want the report", perr, lookups.Load())
	}
	if err := e.db.RevokeWorkspaceGrant(ctx, e.wsA.ID, e.u.ID, ""); err != nil {
		t.Fatal(err)
	}
	for _, member := range []domain.MemberID{e.v.ID, e.u.ID} {
		refused, absent := get(member, run.ID), get(member, "run-missing")
		if refused == nil || refused.Code != protocol.CodeNotFound || !reflect.DeepEqual(refused, absent) {
			t.Fatalf("member %s without View = %+v, on a missing session = %+v; want the same not-found", member, refused, absent)
		}
	}
	if n := lookups.Load(); n != 1 {
		t.Fatalf("report lookups = %d, want none after the granted read", n)
	}
}
