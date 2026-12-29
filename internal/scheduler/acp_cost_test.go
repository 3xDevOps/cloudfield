package scheduler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

type failFirstCost struct {
	events.Bus
	failed atomic.Bool
}

func (b *failFirstCost) Publish(ctx context.Context, e events.Event) (events.Event, error) {
	if _, ok := e.Payload.(events.RunCostPayload); ok && b.failed.CompareAndSwap(false, true) {
		return events.Event{}, errors.New("publish refused")
	}
	return b.Bus.Publish(ctx, e)
}

// charged waits for run's next run.cost event and checks its tokens and
// amount.
func charged(t *testing.T, sub events.Subscription, run domain.RunID, when string, in int64, usd float64) {
	t.Helper()
	timeout := time.After(waitTimeout)
	for {
		select {
		case ev := <-sub.Events():
			p, ok := ev.Payload.(events.RunCostPayload)
			if !ok || ev.RunID != run {
				continue
			}
			if !p.Metered || !p.Increment || p.InputTokens != in || math.Abs(p.CostUSD-usd) > 1e-9 {
				t.Fatalf("%s: run.cost %+v, want %d input tokens and %v", when, p, in, usd)
			}
			return
		case <-timeout:
			t.Fatalf("%s: no run.cost event", when)
		}
	}
}

// savedCost waits for the run's row to record want as the cost it was
// charged.
func (e *testEnv) savedCost(t *testing.T, run domain.RunID, want float64) {
	t.Helper()
	waitFor(t, "the charged total on the session's row", func() bool {
		cost, known, err := e.db.RunAgentCost(t.Context(), run)
		return err == nil && known && math.Abs(cost-want) < 1e-9
	})
}

// reportCost makes the mock agent report usd as its running cost at each
// turn's end.
func (r *acpRuntime) reportCost(usd string) {
	updates := slices.Clone(r.fixture.Prompt.Updates)
	for i, u := range updates {
		updates[i] = bytes.Replace(u, []byte(`"amount": 0.34183850000000005`), []byte(`"amount": `+usd), 1)
	}
	r.fixture.Prompt.Updates = updates
}

func (s *Scheduler) chargeSpend(t *testing.T, run domain.RunID, sp acphost.Spend) {
	t.Helper()
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil {
		t.Fatalf("session %s is not supervised", run)
	}
	s.acp.charge(entry, sp)
}

// forgetCostRow makes the session's row one that does not know its cost.
// pending makes it a row an update left to be filled from the session's
// record.
func (e *testEnv) forgetCostRow(t *testing.T, run domain.RunID, pending bool) {
	t.Helper()
	raw, err := sql.Open("sqlite", filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	var cost any
	if pending {
		cost = -1
	}
	if _, err = raw.ExecContext(t.Context(), `UPDATE runs SET agent_cost = ? WHERE id = ?`, cost, run); err != nil {
		t.Fatal(err)
	}
}

// An Enhanced run is charged what the agent's running cost adds to the total
// on the run's row, which moves only once a charge is published: a failed
// publish is charged with the next total, a stale total adds nothing, and a
// restored session is charged only what its next total adds.
func TestEnhancedRunChargesWhatTheRunningCostAdds(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, func(cfg *Config) { cfg.Bus = &failFirstCost{Bus: cfg.Bus} })
	sub := e.subscribe(t)
	const turnTokens = 2 + 10202 + 16905

	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "again"}, false, nil); err != nil {
		t.Fatal(err)
	}
	charged(t, sub, run.ID, "the turn after a failed publish", 2*turnTokens, 0.3418385)
	e.savedCost(t, run.ID, 0.3418385)
	e.sched.chargeSpend(t, run.ID, acphost.Spend{InputTokens: 1, Total: 0.2})
	e.savedCost(t, run.ID, 0.3418385)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	rt.dropAdapters(t)

	rt.reportCost("0.5")
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	waitFor(t, "resumed session", func() bool { return s2.acp.session(run.ID) != nil })
	if _, err := s2.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "again"}, false, nil); err != nil {
		t.Fatal(err)
	}
	charged(t, sub, run.ID, "the turn after the restart", turnTokens, 0.5-0.3418385)
	e.savedCost(t, run.ID, 0.5)
}

// The total a session was last charged is on its row, with a copy in its
// record, so a server that restores the conversation charges only what the
// agent's next total adds.
func TestTheCostBaselineSurvivesALostSidecar(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.reportCost("2")
	sub := e.subscribe(t)
	run := e.launchACP(t, "say pong")
	charged(t, sub, run.ID, "a total of 2", 2+10202+16905, 2)
	e.sched.chargeSpend(t, run.ID, acphost.Spend{InputTokens: 1, Total: 40})
	charged(t, sub, run.ID, "a total of 40", 1, 38)
	e.savedCost(t, run.ID, 40)
	s2 := e.restartAfter(t, func() {
		rt.dropAdapters(t)
		record, err := os.ReadFile(e.sched.sidecarPath(run.ID))
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(record, &fields); err != nil {
			t.Fatal(err)
		}
		if cost := string(fields["agent_cost"]); cost != "40" {
			t.Fatalf("the session's record has the charged cost %q, want 40 for an older server", cost)
		}
	})
	waitFor(t, "the restored session", func() bool { return s2.acp.session(run.ID) != nil })
	s2.chargeSpend(t, run.ID, acphost.Spend{InputTokens: 1, Total: 40.30})
	charged(t, sub, run.ID, "a total of 40.30 after the restart", 1, 0.30)
	e.savedCost(t, run.ID, 40.30)
}

// A row an update left to be filled takes its cost from the record an older
// server kept it in, and a record with no cost there is a session not
// charged yet: its first total is charged in full. That holds again when
// the update is rolled back after the copy and tried again, with the state
// directory as the first try left it. A row with no cost after the copy
// takes the agent's first total as what the session was charged: its tokens
// are published at no cost, and no later start copies a record's cost.
func TestACostTheRowDoesNotKnow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// retried says an earlier start of this server copied the costs
		// before the update that leaves the row to be filled.
		retried bool
		// pending says the update left the row to be filled.
		pending bool
		record  float64
		// first is what the agent's first total after the restart charges.
		first float64
	}{
		{name: "an older server's record", pending: true, record: 30, first: 0.25},
		{name: "an older server's record of a session not charged yet", pending: true, first: 30.25},
		{name: "a session not charged yet when a rolled back update is retried", retried: true, pending: true, first: 30.25},
		{name: "a row with no cost after the copy", record: 7, first: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt := newACPEnv(t)
			if tc.retried {
				if err := e.sched.copyAgentCosts(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			sub := e.subscribe(t)
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			charged(t, sub, run.ID, "the task's turn", 2+10202+16905, 0.3418385)
			s2 := e.restartAfter(t, func() {
				rt.dropAdapters(t)
				e.forgetCostRow(t, run.ID, tc.pending)
				e.writeOlderRecordCost(t, run.ID, tc.record)
			})
			waitFor(t, "the restored session", func() bool { return s2.acp.session(run.ID) != nil })
			s2.chargeSpend(t, run.ID, acphost.Spend{InputTokens: 1, Total: 30.25})
			charged(t, sub, run.ID, "the first total after the restart", 1, tc.first)
			e.savedCost(t, run.ID, 30.25)
			s2.chargeSpend(t, run.ID, acphost.Spend{InputTokens: 1, Total: 30.5})
			charged(t, sub, run.ID, "the next total", 1, 0.25)
			e.writeOlderRecordCost(t, run.ID, 7)
			if err := s2.copyAgentCosts(t.Context()); err != nil {
				t.Fatal(err)
			}
			e.savedCost(t, run.ID, 30.5)
		})
	}
}

// A session an older server had charged keeps that cost in its record, so
// an update that is rolled back to the database from before it and tried
// again copies the same cost, with the state directory as the first try
// left it.
func TestARetriedUpdateCopiesTheChargedCostAgain(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	sub := e.subscribe(t)
	run := e.launchACP(t, "say pong")
	charged(t, sub, run.ID, "the task's turn", 2+10202+16905, 0.3418385)
	s2 := e.restartAfter(t, func() {
		rt.dropAdapters(t)
		e.forgetCostRow(t, run.ID, true)
		e.writeOlderRecordCost(t, run.ID, 30)
	})
	waitFor(t, "the session after the first try", func() bool { return s2.acp.session(run.ID) != nil })
	e.savedCost(t, run.ID, 30)
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	rt.dropAdapters(t)
	e.forgetCostRow(t, run.ID, true)
	s3 := e.startNextACP(t)
	waitFor(t, "the session after the second try", func() bool { return s3.acp.session(run.ID) != nil })
	s3.chargeSpend(t, run.ID, acphost.Spend{InputTokens: 1, Total: 30.25})
	charged(t, sub, run.ID, "the first total after the second try", 1, 0.25)
	e.savedCost(t, run.ID, 30.25)
}

// A session whose row does not know its cost says so in its record, so a
// retried update does not copy the record's absent cost as nothing charged:
// the first total is still what the session was charged, at no cost.
func TestARetriedUpdateKeepsACostNotKnown(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	sub := e.subscribe(t)
	run := e.launchACP(t, "say pong")
	charged(t, sub, run.ID, "the task's turn", 2+10202+16905, 0.3418385)
	s2 := e.restartAfter(t, func() {
		rt.dropAdapters(t)
		e.forgetCostRow(t, run.ID, false)
	})
	waitFor(t, "the session after the first try", func() bool { return s2.acp.session(run.ID) != nil })
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	rt.dropAdapters(t)
	e.forgetCostRow(t, run.ID, true)
	s3 := e.startNextACP(t)
	waitFor(t, "the session after the second try", func() bool { return s3.acp.session(run.ID) != nil })
	s3.chargeSpend(t, run.ID, acphost.Spend{InputTokens: 1, Total: 30.25})
	charged(t, sub, run.ID, "the first total after the second try", 1, 0)
	e.savedCost(t, run.ID, 30.25)
}

// writeOlderRecordCost writes cost into the session's record, as an older
// server kept it there.
func (e *testEnv) writeOlderRecordCost(t *testing.T, run domain.RunID, cost float64) {
	t.Helper()
	path := e.sched.sidecarPath(run)
	record, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err = json.Unmarshal(record, &fields); err != nil {
		t.Fatal(err)
	}
	fields["agent_cost"] = cost
	if record, err = json.Marshal(fields); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, record, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A claimed spare opens a new conversation, which is charged from zero even
// when the spare's row does not know what it was charged.
func TestAClaimedSpareIsChargedItsWholeFirstTurn(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	waitItems(t, e.sched, first.ID, "the first task's turn", turnEnded("end_turn", 1))
	spare := e.waitSpare(t)
	e.forgetCostRow(t, spare, false)
	sub := e.subscribe(t)
	if claimed := e.launchClaude(t, "say pong", domain.LaunchOptions{}); claimed.ID != spare {
		t.Fatalf("the launch made %s, want the spare %s", claimed.ID, spare)
	}
	charged(t, sub, spare, "the claimed task's turn", 2+10202+16905, 0.3418385)
	e.savedCost(t, spare, 0.3418385)
}

// A new conversation a Standard session's agent reports counts its cost from
// zero on the session's row, so an Enhanced open of it later charges all of
// its total.
func TestANewStandardConversationCountsItsCostFromZero(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "fix it")
	if err := e.db.SetRunAgentCost(t.Context(), run.ID, 5); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	e.savedCost(t, run.ID, 0)
}
