package scheduler

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// sideRuntime runs serve for side questions and conversation copies, and
// acpRuntime for the main agent.
type sideRuntime struct {
	*acpRuntime
	mu    sync.Mutex
	serve func(in io.Reader, out, stderr io.Writer)
	specs []runtime.ExecSpec
	execs []*acpExec
}

// sideExec is an acpExec with the stderr serve writes.
type sideExec struct {
	*acpExec
	stderr io.Reader
}

func (e *sideExec) Attachment() runtime.Attachment { return e }
func (e *sideExec) Stderr() io.Reader              { return e.stderr }

func (r *sideRuntime) Exec(ctx context.Context, id runtime.ID, argv []string, workDir string) (int, string, string, error) {
	if argv[0] == "head" {
		return 0, `{"updatedAt":1}` + "\n" + `{"type":"session","forkBaseline":{"own":3,"subagents":1}}` + "\n", "", nil
	}
	return r.acpRuntime.Exec(ctx, id, argv, workDir)
}

func (r *sideRuntime) StartExecPipe(ctx context.Context, id runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
	if !strings.HasPrefix(spec.CreationKey, "side-") && !strings.HasPrefix(spec.CreationKey, "copy-") {
		return r.acpRuntime.StartExecPipe(ctx, id, spec)
	}
	cliIn, hostOut := io.Pipe()
	hostIn, cliOut := io.Pipe()
	stderr, cliErr := io.Pipe()
	e := &acpExec{stdin: hostOut, stdout: hostIn, agentIn: cliIn, agentOut: cliOut, done: make(chan struct{})}
	r.mu.Lock()
	serve := r.serve
	r.specs, r.execs = append(r.specs, spec), append(r.execs, e)
	r.mu.Unlock()
	go func() {
		serve(cliIn, cliOut, cliErr)
		for _, c := range []io.Closer{cliIn, cliOut, cliErr} {
			_ = c.Close()
		}
		close(e.done)
	}()
	return &sideExec{acpExec: e, stderr: stderr}, nil
}

// reply answers initialize and the side question it reads with lines.
func reply(lines string) func(io.Reader, io.Writer, io.Writer) {
	return func(in io.Reader, out, _ io.Writer) {
		dec := json.NewDecoder(in)
		for range 2 {
			var req map[string]any
			if dec.Decode(&req) != nil {
				return
			}
		}
		_, _ = io.WriteString(out, `{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{"commands":[]}}}`+"\n"+lines+"\n")
		_, _ = io.Copy(io.Discard, in)
	}
}

func serveMock(in io.Reader, out, _ io.Writer) { acpmock.ServeSideQuestions(in, out) }

func sideAnswer(answer string, synthetic bool) string {
	line, _ := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": "side_question", "response": map[string]any{"response": answer, "synthetic": synthetic},
	}})
	return string(line)
}

// An Enhanced Claude Code session answers side questions through a second
// CLI in its sandbox that resumes its conversation. Its input stays open
// until the answer is read, as the mock, like the CLI, cancels a side
// question whose input ends, and it is stopped once it answered or failed.
func TestAskSideQuestion(t *testing.T) {
	t.Parallel()
	side := &sideRuntime{serve: serveMock}
	e, _ := newACPEnv(t, func(cfg *Config) {
		side.acpRuntime = cfg.Runtime.(*acpRuntime)
		cfg.Runtime = side
	})
	run := e.launchClaudeACP(t, acpmock.PromptWait)
	e.opened(t, run.ID)
	stored, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || stored.HarnessSessionID == "" {
		t.Fatalf("run = %+v, %v; want its conversation recorded", stored, err)
	}

	var wire acpWire
	long := strings.Repeat("x", protocol.SideQuestionAnswerMaxBytes)
	huge := strings.Repeat("e", 1<<20)
	cut := strings.Repeat("e", sideQuestionErrorMax) + "…"
	for _, c := range []struct {
		name, question string
		serve          func(io.Reader, io.Writer, io.Writer)
		answer, err    string
	}{
		{name: "an answer", question: "What is left?", serve: func(in io.Reader, out, _ io.Writer) {
			acpmock.ServeSideQuestions(io.TeeReader(in, &wire), out)
		}, answer: "Side answer: What is left?"},
		{name: "an error answer", question: acpmock.SideQuestionFail, serve: serveMock,
			err: "the agent's CLI could not answer: acpmock: the side question failed as asked"},
		{name: "a synthetic answer", question: "What is left?", serve: reply(sideAnswer("API Error: 529 overloaded", true)),
			err: "API Error: 529 overloaded"},
		{name: "a CLI that exits first", question: "What is left?", serve: func(_ io.Reader, _, stderr io.Writer) {
			_, _ = io.WriteString(stderr, "No conversation found with session ID\n")
		}, err: "No conversation found with session ID"},
		{name: "a long answer after a long line", question: "What is left?",
			serve: reply(`{"type":"system","subtype":"hook_response","output":"` + strings.Repeat("x", 2<<20) + `"}` + "\n" + sideAnswer(long, false)), answer: long},
		{name: "an answer over the cap", question: "What is left?", serve: reply(sideAnswer(long+"x", false)),
			err: "the answer is longer than 131072 bytes"},
		{name: "a huge synthetic answer", question: "What is left?", serve: reply(sideAnswer(huge, true)), err: cut},
		{name: "a huge error answer", question: "What is left?",
			serve: reply(`{"type":"control_response","response":{"subtype":"error","request_id":"side_question","error":"` + huge + `"}}`), err: cut},
	} {
		side.mu.Lock()
		side.serve = c.serve
		side.mu.Unlock()
		answer, err := e.sched.AskSideQuestion(t.Context(), run.ID, SideQuestionRequest{Mode: run.Mode, Harness: run.Harness, Conversation: stored.HarnessSessionID,
			Question: c.question, History: []SideExchange{{Question: "Which file?", Response: "main.go"}}})
		switch {
		case c.err == "" && (err != nil || answer != c.answer):
			t.Errorf("%s: answer %.80q, error %v; want %.80q", c.name, answer, err, c.answer)
		case c.err != "" && (err == nil || !strings.HasSuffix(err.Error(), c.err)):
			t.Errorf("%s: answer %.80q, error %v; want an error ending %q", c.name, answer, err, c.err)
		}
	}
	wire.mu.Lock()
	sent := wire.data.String()
	wire.mu.Unlock()
	if want := `{"request":{"subtype":"side_question","question":"What is left?","history":[{"question":"Which file?","response":"main.go"}]},` +
		`"request_id":"side_question","type":"control_request"}`; !strings.HasPrefix(sent, `{"request":{"subtype":"initialize"},"request_id":"init","type":"control_request"}`+"\n"+want+"\n") {
		t.Errorf("sent the CLI %q, want initialize, then %s", sent, want)
	}
	side.mu.Lock()
	defer side.mu.Unlock()
	if want := "claude-agent-acp --cli -p --resume " + stored.HarnessSessionID; !strings.Contains(strings.Join(side.specs[0].Argv, " "), want) ||
		side.specs[0].WorkingDir != "/workspace" || !slices.Contains(side.specs[0].Env, enhancedExecEnv[0]) {
		t.Fatalf("exec = %+v, want %v... in the checkout with the Enhanced environment", side.specs[0], want)
	}
	for i, exec := range side.execs {
		if !exec.exited() {
			t.Errorf("side question %d left its CLI running", i)
		}
	}
}

func TestAssistantSideQuestionHasNoAccessToTheConversationOrTools(t *testing.T) {
	t.Parallel()
	side := &sideRuntime{serve: serveMock}
	e, _ := newACPEnv(t, func(cfg *Config) {
		side.acpRuntime = cfg.Runtime.(*acpRuntime)
		cfg.Runtime = side
	})
	id := runtime.ExecIdentity{ContainerID: "assistant"}
	answer, err := e.sched.AnswerAssistantSideQuestion(t.Context(), id, "sonnet", []byte("Which tests?"))
	if err != nil || answer != "Side answer: Which tests?" {
		t.Fatalf("answer = %s, %v", answer, err)
	}
	side.mu.Lock()
	defer side.mu.Unlock()
	spec := side.specs[0]
	tools := slices.Index(spec.Argv, "--tools")
	if tools < 0 || spec.Argv[tools+1] != "" || spec.WorkingDir != AssistantCwd || !slices.Contains(spec.Argv, "--no-session-persistence") ||
		!slices.Contains(spec.Argv, "--strict-mcp-config") || !slices.Contains(spec.Argv, "sonnet") || slices.Contains(spec.Argv, "--resume") || !side.execs[0].exited() {
		t.Fatalf("unexpected Assistant exec: %+v", spec)
	}
}

func TestStandardSideQuestionUsesTaskWithoutTerminalAccess(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, Task: "Check the parser", Harness: "antigravity", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	asked := 0
	req := SideQuestionRequest{Mode: run.Mode, Harness: run.Harness, Question: "What is it doing?", History: []SideExchange{{Question: "What failed?", Response: "Parser tests"}}, Assistant: func(_ context.Context, prompt []byte) (string, error) {
		asked++
		if !strings.Contains(string(prompt), "Check the parser") || !strings.Contains(string(prompt), "Parser tests") {
			t.Fatalf("missing session task or earlier answer on an ID-less session: %s", prompt)
		}
		return "Checking the parser.", nil
	}}
	if got, err := e.sched.AskSideQuestion(t.Context(), run.ID, req); err != nil || got != "Checking the parser." {
		t.Fatalf("side answer = %s, %v", got, err)
	}
	req.Conversation = "obsolete"
	if _, err := e.sched.AskSideQuestion(t.Context(), run.ID, req); err == nil || asked != 1 {
		t.Fatal("sent context for a different conversation")
	}
}

// A session whose agent has not opened its conversation has nothing to
// answer from.
func TestAskSideQuestionNeedsAConversation(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, Task: "t", Harness: "claude",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.AskSideQuestion(t.Context(), run.ID, SideQuestionRequest{Mode: run.Mode, Harness: run.Harness, Question: "What is left?"}); err == nil ||
		err.Error() != "the agent has not started its conversation yet" {
		t.Fatalf("ask = %v", err)
	}
}
