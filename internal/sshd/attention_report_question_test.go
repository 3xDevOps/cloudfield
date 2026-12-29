package sshd

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// The liaison's "missed questions for an hour": a question a lead put in
// the questions field of its success report sat unseen while Needs you
// showed only the session's permission request. Here the session reports
// success with a question through its coordination socket, as
// `cloudfield-internal report` does, while a permission request waits on
// the same session; after the one run.question event the filing
// publishes, and with nothing else read or sent, attention.list must hold
// the question as an ask item of its own beside the session's permission
// row.
func TestReportedQuestionIsInNeedsYouAfterItsEvent(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	// Unix socket paths must stay short.
	dir, err := os.MkdirTemp("", "aq-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	svc, err := coord.New(coord.Config{Dir: filepath.Join(dir, "coord"), Store: e.store, Mail: e.db, Bus: e.bus, Peers: noOverlaps{},
		Questions: e.db, Evidence: &handlerEvidenceService{capture: protocol.EvidencePacket{ID: "ev_report"}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	e.srv.cfg.Services.Questions = svc

	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "ship it", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err = e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{
		ID: "req-1", Kind: acphost.RequestPermission, Title: "Run npm test",
		Options: []acphost.Option{{ID: "a1", Name: "Allow", Kind: "allow_once"}, {ID: "r1", Name: "Reject", Kind: "reject_once"}},
	}}}
	e.runs.mu.Unlock()
	runDir, err := svc.Provision(ctx, run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("unix", filepath.Join(runDir, coordtransport.SocketName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunQuestion}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })

	var reported protocol.CoordReportResult
	if err = protocol.NewClient(conn).Call(protocol.MethodCoordReport, protocol.CoordReportParams{
		Outcome: protocol.CoordOutcomeSuccess, Summary: "Fixed the flaky test; go test passes", IdempotencyKey: "report-1",
		Questions: []protocol.CoordQuestion{{Text: "Deploy to staging too?", CoordQuestionChoice: protocol.CoordQuestionChoice{
			Options: []protocol.CoordQuestionOption{{ID: "yes", Label: "Deploy"}, {ID: "no", Label: "Skip"}}, Pick: "no", Reason: "staging is busy",
		}}},
	}, &reported); err != nil {
		t.Fatalf("coord.report: %v", err)
	}
	if len(reported.QuestionIDs) != 1 {
		t.Fatalf("report filed questions %v; want the one asked", reported.QuestionIDs)
	}
	asked := reported.QuestionIDs[0]
	select {
	case ev := <-sub.Events():
		if p := ev.Payload.(events.RunQuestionPayload); ev.RunID != run.ID || p.QuestionID != asked || p.State != protocol.QuestionOpen {
			t.Fatalf("run.question event = %+v %+v; want %s open on %s", ev, p, asked, run.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("filing the report's question published no run.question event")
	}

	asks, rows := asksOf(attentionResult(t, e, e.member.ID).Items)
	item, listed := asks[asked]
	if !listed || item.RunID != string(run.ID) || item.Question.Text != "Deploy to staging too?" || item.Question.Pick != "no" || len(item.Question.Options) != 2 {
		t.Fatalf("Needs you asks %+v; want %s of %s", asks, asked, run.ID)
	}
	if got := rows[string(run.ID)]; len(got) != 1 || got[0] != protocol.AttentionKindPermission {
		t.Fatalf("session lists %v beside its question; want its permission row", got)
	}
}
