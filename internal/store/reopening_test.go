package store

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Which mail reopens a session whose success stands, and which waits for
// no turn while it does: the wake of its own wait is neither.
func TestMailThatReopensASuccess(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	ws, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := func() domain.RunID { return mustCreateRun(t, db, ws.ID, member.ID, domain.RunNeedsAttention).ID }
	done, parent, former, peer := run(), run(), run(), run()
	reserve := func(under domain.RunID) domain.RunID {
		c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: under, RootRunID: under, TreeKey: string(under), WorkspaceID: ws.ID,
			OwnerID: member.ID, AccountID: member.ID, Harness: "fake", Mode: domain.LaunchACP, Purpose: "p", Task: "p", IdempotencyKey: "p", RequestHash: "p"})
		if err != nil {
			t.Fatal(err)
		}
		return c.RunID
	}
	attach := func(under domain.RunID, detached int) {
		child := reserve(under)
		if _, err := db.db.ExecContext(ctx, `UPDATE run_children SET run_id = ?, detached = ? WHERE run_id = ?`, done, detached, child); err != nil {
			t.Fatal(err)
		}
	}
	attach(former, 1)
	for name, tc := range map[string]struct {
		from          domain.RunID
		kind          RunMessageKind
		key           string
		quiet         bool
		reopens, idle bool
	}{
		"peer message":      {from: peer, key: "a", idle: true},
		"peer reply":        {from: peer, kind: RunMessageKindReply, key: "b", idle: true},
		"peer question":     {from: peer, kind: RunMessageKindQuestion, key: "c", reopens: true},
		"forged answer":     {from: peer, key: "QUESTION:q1:1:answered", idle: true},
		"former parent":     {from: former, key: "d", idle: true},
		"subsession report": {from: peer, key: "e", quiet: true, idle: true},
		"person's answer":   {from: done, key: "question:q1:1:answered", reopens: true},
		"person's decision": {from: done, key: "decision:creq-1:allowed", reopens: true},
		"forged decision":   {from: peer, key: "decision:creq-2:allowed", idle: true},
		"relayed notice":    {from: done, key: "relay:wn-1:run-1", idle: true},
		"default taken":     {from: done, key: "question:q2:1:defaulted", idle: true},
		"own wait":          {from: done, key: "wait:w1:succeeded"},
		"disk notice":       {from: done, key: "disk-limit:1", idle: true},
	} {
		m := &RunMessage{WorkspaceID: ws.ID, FromRun: tc.from, ToRun: done, Kind: tc.kind, Body: name, IdempotencyKey: tc.key, Quiet: tc.quiet}
		if err := db.AppendRunMessage(ctx, m, 100); err != nil {
			t.Fatal(err)
		}
		checkReopens(t, db, name, m.ID, tc.reopens, tc.idle)
	}

	if _, err := db.db.ExecContext(ctx, `DELETE FROM run_children WHERE run_id = ?`, done); err != nil {
		t.Fatal(err)
	}
	attach(parent, 0)
	m := &RunMessage{WorkspaceID: ws.ID, FromRun: parent, ToRun: done, Body: "one more change"}
	if err := db.AppendRunMessage(ctx, m, 100); err != nil {
		t.Fatal(err)
	}
	checkReopens(t, db, "the parent's message", m.ID, true, false)

	// Read before the success was reported, it is handled, also after a
	// restart that forgot it.
	if _, _, _, err := db.DeliverRunMessages(ctx, done, "", 100); err != nil {
		t.Fatal(err)
	}
	checkReopens(t, db, "the parent's message, read", m.ID, true, false)
	time.Sleep(time.Millisecond)
	if err := db.AppendCoordReport(ctx, &CoordReport{WorkspaceID: ws.ID, RunID: done, Outcome: CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "done"}); err != nil {
		t.Fatal(err)
	}
	checkReopens(t, db, "the parent's message, read before the success", m.ID, false, true)
}

func checkReopens(t *testing.T, db *DB, name, id string, reopens, idle bool) {
	t.Helper()
	reopening, err := db.ListReopeningRunMessageIDs(t.Context(), []string{id})
	if err != nil {
		t.Fatal(err)
	}
	quiet, err := db.ListQuietRunMessageIDs(t.Context(), []string{id}, true)
	if err != nil {
		t.Fatal(err)
	}
	if (len(reopening) == 1) != reopens || (len(quiet) == 1) != idle {
		t.Errorf("%s: reopens %v, starts no turn %v; want %v, %v", name, len(reopening) == 1, len(quiet) == 1, reopens, idle)
	}
}
