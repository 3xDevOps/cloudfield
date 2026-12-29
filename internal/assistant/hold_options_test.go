package assistant

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// With the assistant-wake option off, turning the Assistant off and on
// leaves a rule, auto-approval and a grant deciding as they did: no hold is
// named on a decision, in the status or in a resume. Turning the option on
// later makes the hold the member's Off wrote take effect, named as any
// hold.
func TestWithBothOptionsOffOffAndOnChangeNothing(t *testing.T) {
	w := newResumeWorld(t)
	ctx := t.Context()
	withWake := func(wake bool) *Service {
		svc := New(Config{Dir: filepath.Join(t.TempDir(), "assistant"), Store: w.db, Host: &fakeHost{}, Wake: wake,
			Caller: func(domain.MemberID) tools.Caller { return w.caller }})
		t.Cleanup(func() { _ = svc.Close() })
		return svc
	}
	w.svc = withWake(false)
	run := &domain.Run{WorkspaceID: w.ws.ID, MemberID: w.member, Task: "fix the parser", Harness: "claude", Mode: domain.LaunchACP, ACP: true,
		Status: domain.RunRunning}
	if err := w.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := w.db.SetWorkspaceQuestions(ctx, w.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	q := &store.Question{RunID: run.ID, Source: "ask", IdempotencyKey: "ask-1", Text: "Merge now?", Urgency: "blocking",
		Options: []store.QuestionOption{{ID: "merge", Label: "Merge"}, {ID: "wait", Label: "Wait"}}}
	if _, err := w.db.CreateQuestion(ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	w.killRule(w.ws)
	w.autoApprove()
	g := w.grant(0)
	person := grant.Origin{Name: "person", Running: true}
	calls := map[string]grant.Call{
		"rule": {Origin: person, Member: w.member, Method: protocol.MethodRunKill, Params: json.RawMessage(`{"run_id":"` + string(run.ID) + `"}`), Confirmed: true},
		"auto-approval": {Origin: person, Member: w.member, Method: protocol.MethodRunLaunch,
			Params: json.RawMessage(`{"workspace_id":"` + string(w.ws.ID) + `","harness":"claude","task":"t"}`), Confirmed: true},
		"grant": {Origin: person, Member: w.member, Method: protocol.MethodQuestionAnswer,
			Params: json.RawMessage(`{"question_id":"` + q.ID + `","option_id":"merge"}`), Confirmed: true},
	}
	decide := func(svc *Service) map[string]grant.Decision {
		t.Helper()
		out := map[string]grant.Decision{}
		for path, c := range calls {
			d, err := svc.grants.Decide(ctx, c)
			if err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			out[path] = d
		}
		return out
	}
	before := decide(w.svc)
	if d := before["grant"]; d.Kind != grant.Pass || d.GrantID != g.ID || d.GrantVersion != g.Version {
		t.Fatalf("the grant's decision = %+v; want a pass under %s v%d", d, g.ID, g.Version)
	}
	for _, path := range []string{"rule", "auto-approval"} {
		if d := before[path]; d.Kind != grant.Rules || d.Held {
			t.Fatalf("the %s's decision = %+v; want the rules to decide", path, d)
		}
	}

	w.offAndOn()
	after := decide(w.svc)
	for path, d := range after {
		if d != before[path] || d.Held || strings.Contains(d.Reason, "held") {
			t.Fatalf("the %s's decision after Off and On = %+v; want %+v, with no hold", path, d, before[path])
		}
	}
	if list, held, err := w.svc.ResumeList(ctx, w.member); held || err != nil {
		t.Fatalf("resume list = %+v, held %v, %v; want nothing held", list, held, err)
	}
	if st := w.statusResume(); st != nil {
		t.Fatalf("status names a hold: %+v", st)
	}
	if ok, err := w.svc.ResumeHold(ctx, w.member, "any", store.GrantWriter{By: w.member, Via: "cli"}); ok || err != nil {
		t.Fatalf("resume = %v, %v; want nothing to resume", ok, err)
	}

	waking := withWake(true)
	held := decide(waking)
	if d := held["rule"]; d.Kind != grant.CardOnly || !d.Held || !strings.HasPrefix(d.Reason, "held since ") {
		t.Fatalf("the rule's decision once assistant-wake is on = %+v; want a card naming the hold", d)
	}
	if list, ok, err := waking.ResumeList(ctx, w.member); !ok || err != nil || len(list.Items) != 3 {
		t.Fatalf("resume list once assistant-wake is on = %+v, held %v, %v; want the rule, auto-approval and grant", list, ok, err)
	}
}
