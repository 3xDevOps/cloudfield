package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// coveringTest is a test, in a package directory from the repository's
// root, as package/TestName or package/TestName/subtest.
type coveringTest struct{ dir, test string }

// serviceAudited are the Assistant's writes the Assistant service answers
// and audits itself, each with the test that covers its audit.
var serviceAudited = map[string]coveringTest{
	protocol.MethodAssistantRemember:       {"internal/assistant", "TestOnlyRememberAndForgetAreAuditedByTheService"},
	protocol.MethodAssistantForget:         {"internal/assistant", "TestOnlyRememberAndForgetAreAuditedByTheService"},
	protocol.MethodAssistantMyMemoryWrite:  {"internal/assistant", "TestTheServicesOwnWritesAreAudited/" + protocol.MethodAssistantMyMemoryWrite},
	protocol.MethodAssistantMyMemoryRetire: {"internal/assistant", "TestTheServicesOwnWritesAreAudited/" + protocol.MethodAssistantMyMemoryRetire},
	protocol.MethodAssistantPresent:        {"internal/assistant", "TestTheServicesOwnWritesAreAudited/" + protocol.MethodAssistantPresent},
}

// TestAssistantWriteCallsHaveAuditRows calls every method the Assistant may
// call that changes state and the server answers, refused or not: each
// leaves one row with via assistant. The writes of serviceAudited are
// answered and audited by the Assistant service.
func TestAssistantWriteCallsHaveAuditRows(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	writes := tools.WriteMethods()
	if len(writes) == 0 {
		t.Fatal("the Assistant offers no write method")
	}
	writes = slices.DeleteFunc(writes, func(m string) bool {
		_, ok := serviceAudited[m]
		return ok
	})
	params := json.RawMessage(`{"run_id":"run-none"}`)
	for _, method := range writes {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = e.srv.AssistantLocal(e.member.ID).Call(ctx, method, params)
		cancel()
	}
	entries, err := e.db.ListAudit(context.Background(), store.AuditQuery{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]int{}
	for _, a := range entries {
		if a.Via != ViaAssistant {
			t.Errorf("audit row %s via %q, want %q", a.Method, a.Via, ViaAssistant)
		}
		rows[a.Method]++
	}
	for _, method := range writes {
		if rows[method] != 1 {
			t.Errorf("%s left %d audit rows, want 1", method, rows[method])
		}
	}
}

// failingAudit is the store with an audit table that takes no entry.
type failingAudit struct{ storetest.Unscoped }

func (failingAudit) AddAudit(context.Context, *store.AuditEntry) error {
	return errors.New("disk I/O error")
}

// TestAssistantWriteRefusedWithoutItsAuditEntry refuses an Assistant's
// write whose audit entry cannot be written before it runs: the handler
// never runs.
func TestAssistantWriteRefusedWithoutItsAuditEntry(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Store = failingAudit{c.Store.(storetest.Unscoped)} })
	turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "turn-1"})
	_, err := e.srv.AssistantLocal(e.member.ID).Call(turn, protocol.MethodRunPause, json.RawMessage(`{"run_id":"`+string(e.run.ID)+`"}`))
	want := "audit: run.pause did not run: its audit entry could not be written: disk I/O error"
	if err == nil || err.Code != protocol.CodeInternal || err.Message != want {
		t.Fatalf("Assistant write without its audit entry = %v, want %q", err, want)
	}
	if calls := e.runs.Calls(); slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "pause:") }) {
		t.Fatalf("scheduler calls = %v, want no pause", calls)
	}
}

// TestAssistantWriteEntryIsWrittenThenFinished finds an Assistant's write
// entry committed, pending and listed as not recorded, while the write
// runs, and the same entry finished once it returns.
func TestAssistantWriteEntryIsWrittenThenFinished(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	started, release := e.runs.blockPause()
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "turn-1"})
	done := make(chan *protocol.Error, 1)
	go func() {
		_, perr := e.srv.AssistantLocal(e.member.ID).Call(turn, protocol.MethodRunPause, json.RawMessage(`{"run_id":"`+string(e.run.ID)+`"}`))
		done <- perr
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("run.pause never reached the scheduler")
	}
	during, err := e.db.ListAudit(t.Context(), store.AuditQuery{Limit: 10})
	if err != nil || len(during) != 1 || !during[0].Pending || during[0].Method != protocol.MethodRunPause || during[0].Target != string(e.run.ID) {
		t.Fatalf("entries while run.pause runs = %+v, %v; want one pending entry naming %s", during, err, e.run.ID)
	}
	raw, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodAuditList, json.RawMessage(`{"mine":true}`))
	if perr != nil {
		t.Fatal(perr)
	}
	var page protocol.AuditListResult
	if err = json.Unmarshal(raw, &page); err != nil || len(page.Entries) != 1 || page.Entries[0].Outcome != protocol.AuditOutcomeNotRecorded {
		t.Fatalf("audit.list while run.pause runs = %s, %v; want one entry with outcome %q", raw, err, protocol.AuditOutcomeNotRecorded)
	}
	free()
	select {
	case perr = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("run.pause never returned")
	}
	if perr != nil {
		t.Fatalf("run.pause = %v", perr)
	}
	after, err := e.db.ListAudit(t.Context(), store.AuditQuery{Limit: 10})
	if err != nil || len(after) != 1 || after[0].Seq != during[0].Seq || after[0].Pending || after[0].Code != 0 || after[0].Target != string(e.run.ID) {
		t.Fatalf("entries after run.pause = %+v, %v; want entry %d finished", after, err, during[0].Seq)
	}
}

// failingFinish is the store that takes an audit entry but no outcome.
type failingFinish struct{ storetest.Unscoped }

func (failingFinish) FinishAudit(context.Context, int64, *store.AuditEntry) error {
	return errors.New("disk I/O error")
}

// TestAssistantPendingAnswerNamesItsQuestionAndGrant leaves the entry of
// an Assistant's granted answer whose outcome was not recorded naming the
// question and the grant it passed under, never the answer's words.
func TestAssistantPendingAnswerNamesItsQuestionAndGrant(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.Store = failingFinish{c.Store.(storetest.Unscoped)} })
	svc := questionService(t, e)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	const words = "rebase onto main first"
	turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"})
	pass := grants.WithPass(turn, grants.Passed{Origin: "person", NeedKey: "question:" + id, GrantID: "grant-1", GrantVersion: 2})
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, Text: words})
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(pass, protocol.MethodQuestionAnswer, raw); perr != nil {
		t.Fatalf("answer under the grant: %v", perr)
	}
	entries, err := e.db.ListAudit(t.Context(), store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var answers []*store.AuditEntry
	for _, a := range entries {
		if strings.Contains(fmt.Sprintf("%+v", *a), words) {
			t.Fatalf("audit entry %+v holds the answer's words", *a)
		}
		if a.Method == protocol.MethodQuestionAnswer {
			answers = append(answers, a)
		}
	}
	if len(answers) != 1 {
		t.Fatalf("question.answer entries = %+v, want one", answers)
	}
	a := answers[0]
	if !a.Pending || a.Via != ViaAssistant || a.Target != id || a.Origin != "person" || a.NeedKey != "question:"+id ||
		a.Approval != store.ApprovalGrant || a.GrantID != "grant-1" || a.GrantVersion != 2 {
		t.Fatalf("pending answer entry = %+v, want it to name question %s and grant-1 v2", *a, id)
	}
	out, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodAuditList, json.RawMessage(`{"mine":true}`))
	if perr != nil {
		t.Fatal(perr)
	}
	var page protocol.AuditListResult
	if err = json.Unmarshal(out, &page); err != nil {
		t.Fatal(err)
	}
	listed := slices.IndexFunc(page.Entries, func(w protocol.AuditEntry) bool { return w.Method == protocol.MethodQuestionAnswer })
	if listed < 0 || page.Entries[listed].Target != id || page.Entries[listed].Outcome != protocol.AuditOutcomeNotRecorded {
		t.Fatalf("audit.list = %s, want question.answer on %s with outcome %q", out, id, protocol.AuditOutcomeNotRecorded)
	}
}
