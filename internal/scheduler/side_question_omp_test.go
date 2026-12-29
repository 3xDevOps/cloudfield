package scheduler

import (
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestOMPSideQuestionBesideAWorkingAgent(t *testing.T) {
	t.Parallel()
	var wire acpWire
	side := &sideRuntime{serve: func(in io.Reader, out, _ io.Writer) {
		acpmock.ServeOMPSideQuestion(io.TeeReader(in, &wire), out)
	}}
	e, _ := newACPEnv(t, func(cfg *Config) {
		side.acpRuntime = cfg.Runtime.(*acpRuntime)
		cfg.Runtime = side
	})
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, acpmock.PromptWait, "omp", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, run.ID)
	_, conversation, turn, working := e.sched.AgentTurn(run.ID)
	if !working {
		t.Fatal("the main turn did not start")
	}
	log := e.sched.acp.session(run.ID).Log()
	if err = log.Append(&acphost.Item{Kind: acphost.KindToolCall, ToolCall: &acphost.ToolCall{ID: "check", Title: "go test", Status: "failed", Output: "parser failed"}}); err != nil {
		t.Fatal(err)
	}
	for range 300 {
		if err = log.Append(&acphost.Item{Kind: acphost.KindThought, Message: &acphost.Message{Text: "thinking"}}); err != nil {
			t.Fatal(err)
		}
	}
	const question = "What is left? @notes\n/another command"
	history := []SideExchange{{Question: "Which file?", Response: "main.go"}}
	answer, err := e.sched.AskSideQuestion(t.Context(), run.ID, SideQuestionRequest{Mode: run.Mode, Harness: run.Harness, Conversation: conversation, Question: question, History: history})
	if err != nil || answer != "Side answer: "+question {
		t.Fatalf("side answer = %q, %v", answer, err)
	}
	if _, current, now, active := e.sched.AgentTurn(run.ID); !active || current != conversation || now != turn {
		t.Fatalf("main turn changed: conversation %q turn %d active %t", current, now, active)
	}
	wire.mu.Lock()
	defer wire.mu.Unlock()
	var request struct{ Question string }
	if err = json.Unmarshal(wire.data.Bytes(), &request); err != nil || !strings.Contains(request.Question, acpmock.PromptWait) || !strings.Contains(request.Question, "main.go") || !strings.Contains(request.Question, "parser failed") {
		t.Fatalf("side prompt = %s, %v; want the task, failed check and previous side answer", wire.data.String(), err)
	}
	side.mu.Lock()
	defer side.mu.Unlock()
	argv := side.specs[0].Argv
	if !slices.Contains(argv, "--thinking=high") {
		t.Fatalf("side CLI did not take the agent's live thinking level: %q", argv)
	}
	if !slices.Contains(argv, "--no-session") || !slices.Contains(argv, "--no-tools") || strings.Contains(strings.Join(argv, " "), conversation) || !side.execs[0].exited() {
		t.Fatalf("want a separate tool-free CLI that has stopped; got %q", argv)
	}
}

func TestOMPSideInputKeepsOnlyRecentMainChat(t *testing.T) {
	t.Parallel()
	items := []acphost.Item{
		{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "user", Text: "earlier conversation"}},
		{Kind: acphost.KindReset},
		{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "user", Text: "before a new Standard conversation"}},
		{Kind: acphost.KindNotice, Notice: &acphost.Notice{Title: "Switched from Standard"}},
		{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "user", Text: "build it"}},
		{Kind: acphost.KindThought, Message: &acphost.Message{Text: "thinking"}},
		{Kind: acphost.KindMessage, Message: &acphost.Message{ParentID: "subagent", Text: "not the main agent"}},
		{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "assistant", MessageID: "a", Text: "test"}},
		{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "assistant", MessageID: "a", Text: "ing"}},
	}
	log, err := acphost.OpenLog(filepath.Join(t.TempDir(), "chat"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	for i := range items {
		if err = log.Append(&items[i]); err != nil {
			t.Fatal(err)
		}
	}
	req := SideQuestionRequest{Question: "Done?", History: []SideExchange{{Question: "old", Response: strings.Repeat("x", 64<<10)}, {Question: "Which?", Response: "A"}}}
	data, err := chatSideInput(t.Context(), log, req, store.LatestReport{})
	if want := `{"conversation":[{"role":"user","text":"build it"},{"role":"assistant","text":"testing"}],"activity":{},"history":[{"question":"Which?","response":"A"}],"question":"Done?"}`; err != nil || string(data) != want {
		t.Fatalf("prompt = %.400s, %v; want %s", data, err, want)
	}
}

func TestOMPSideQuestionWaitsForTheFinalRecord(t *testing.T) {
	t.Parallel()
	const start = `{"type":"ready"}
{"type":"btw_record","record":{"status":"running","answer":"partial"}}
{"type":"response","id":"side_question","success":true}
{"type":"btw_delta","delta":"partial"}
`
	for _, c := range []struct{ frames, answer, failure string }{
		{start + `{"type":"btw_record","record":{"status":"complete","answer":"finished"}}`, "finished", ""},
		{start, "", errSideQuestionExited.Error()},
		{start + `{"type":"btw_record","record":{"status":"cancelled","answer":"partial"}}`, "", "cancelled"},
		{`{"type":"response","id":"side_question","success":false,"error":"unknown command"}`, "", "unknown command"},
		{start + `{"type":"btw_record","record":{"status":"complete","answer":"` + strings.Repeat("x", protocol.SideQuestionAnswerMaxBytes+1) + `"}}`, "", "longer than 131072 bytes"},
	} {
		got, err := askOMPSideQuestion(io.Discard, strings.NewReader(c.frames), []byte("question"))
		if got != c.answer || (err == nil) != (c.failure == "") || err != nil && !strings.HasSuffix(err.Error(), c.failure) {
			t.Errorf("response = %.80q, %v; want %q, %q", got, err, c.answer, c.failure)
		}
	}
}
