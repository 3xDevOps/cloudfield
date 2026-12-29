package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestCarriedSideQuestionPromptReadByKind: the prompt the Assistant of a
// member outside a carried session's tree answers a side question from
// holds the line in place of the session's report, conversation, recorded
// activity and earlier answers, with the task and question a person
// wrote; the tree owner's Assistant reads them.
func TestCarriedSideQuestionPromptReadByKind(t *testing.T) {
	t.Parallel()
	for _, mode := range []domain.LaunchMode{domain.LaunchTUI, domain.LaunchACP} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			ctx := t.Context()
			run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, Task: "Check the parser",
				Harness: "claude", Mode: mode, ACP: mode == domain.LaunchACP, Status: domain.RunRunning}
			if err := e.db.CreateRun(ctx, run); err != nil {
				t.Fatal(err)
			}
			if _, err := e.db.AdoptCarriedTrees(ctx, e.member.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
				t.Fatalf("carry the tree: %v", err)
			}
			report := &store.CoordStateReport{RunID: run.ID, IdempotencyKey: "r", Outcome: "answered", Summary: "quokkareport", CreatedAt: time.Now().UTC()}
			if _, err := e.db.RecordCoordStateReport(ctx, report); err != nil {
				t.Fatal(err)
			}
			if err := e.db.MarkCoordStateReportApplied(ctx, run.ID, "r"); err != nil {
				t.Fatal(err)
			}
			if mode == domain.LaunchACP {
				path := e.sched.cfg.PTY.ItemLogPath(run.ID)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				log, err := acphost.OpenLog(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = log.Close() })
				for _, item := range []acphost.Item{
					{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "assistant", Text: "quokkamessage"}},
					{Kind: acphost.KindPlan, Plan: []acphost.PlanEntry{{Content: "quokkaplan", Status: "in_progress"}}},
					{Kind: acphost.KindToolCall, ToolCall: &acphost.ToolCall{ID: "t", Title: "quokkatool", Output: "quokkaoutput"}},
				} {
					if err := log.Append(&item); err != nil {
						t.Fatal(err)
					}
				}
			}
			svc := carry.NewService(e.db, carry.NoMarks{}, nil)
			ask := func(reader domain.MemberID) string {
				t.Helper()
				var prompt string
				req := SideQuestionRequest{Mode: run.Mode, Harness: run.Harness, Question: "What is it doing?",
					History: []SideExchange{{Question: "What failed?", Response: "quokkaanswer"}}, Reads: svc.Reads(carry.Viewer{Member: reader}),
					IncludeActivity: mode == domain.LaunchACP,
					Assistant: func(_ context.Context, p []byte) (string, error) {
						prompt = string(p)
						return "ok", nil
					}}
				if _, err := e.sched.AskSideQuestion(ctx, run.ID, req); err != nil {
					t.Fatalf("side question: %v", err)
				}
				return prompt
			}
			owner := ask(e.member.ID)
			if mode == domain.LaunchTUI && (!strings.Contains(owner, "quokkareport") || !strings.Contains(owner, "quokkaanswer")) {
				t.Errorf("the owner's Assistant is asked %s, want the report and the earlier answer", owner)
			}
			if mode == domain.LaunchACP && (!strings.Contains(owner, "quokkamessage") || !strings.Contains(owner, "quokkatool") || !strings.Contains(owner, "quokkaplan")) {
				t.Errorf("the owner's Assistant is asked %s, want the conversation and its activity", owner)
			}
			outsider := ask("mem-outsider")
			if strings.Contains(outsider, "quokka") || !strings.Contains(outsider, carry.HiddenLineNoName) || !strings.Contains(outsider, "What failed?") ||
				!strings.Contains(outsider, "What is it doing?") || mode == domain.LaunchTUI && !strings.Contains(outsider, "Check the parser") {
				t.Errorf("an outsider's Assistant is asked %s, want the line in place of what the session wrote", outsider)
			}
		})
	}
}
