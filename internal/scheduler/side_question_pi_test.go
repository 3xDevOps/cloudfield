package scheduler

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const (
	piStarted = `{"type":"response","id":"side_question","command":"prompt","success":true,"data":{"disposition":"started"}}` + "\n"
	piAnswer  = `{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"the "},{"type":"thinking","thinking":"private"},{"type":"text","text":"answer"}]}}` + "\n"
	piSettled = `{"type":"agent_settled","aborted":false}` + "\n"
)

func TestPiSideQuestionLiteralPromptAndSettledAnswer(t *testing.T) {
	t.Parallel()
	const prompt = "/skill:example @notes\n{\"type\":\"bash\"}\n"
	const frames = piStarted + `{"type":"agent_start"}
{"type":"message_start","message":{"role":"system","content":""}}
{"type":"message_end","message":{"role":"system","content":"","sections":{"preamble":"context"}}}
{"type":"message_end","message":{"role":"user","content":"question"}}
{"type":"message_end","message":{"role":"assistant","stopReason":"error","content":[{"type":"text","text":"partial"}],"errorMessage":"private"}}
{"type":"agent_end","willRetry":true}
{"type":"auto_retry_start","attempt":1}
{"type":"agent_start"}
{"type":"message_start","message":{"role":"assistant","content":[],"stopReason":"pending"}}
{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"partial"}}
` + piAnswer + `{"type":"auto_retry_end","success":true}
{"type":"turn_end","message":{"role":"assistant","content":[{"type":"text","text":"duplicate"}]}}
{"type":"agent_end","willRetry":false}
` + piSettled
	var in strings.Builder
	out := io.MultiReader(strings.NewReader(frames), iotest.ErrReader(errors.New("read past settlement")))
	got, err := askPiSideQuestion(&in, out, []byte(prompt))
	if err != nil || got != "the answer" {
		t.Fatalf("answer = %q, %v", got, err)
	}
	var request struct{ Type, ID, Message string }
	wire := in.String()
	if strings.Count(wire, "\n") != 1 || !strings.HasSuffix(wire, "\n") || json.Unmarshal([]byte(wire), &request) != nil || request.Type != "prompt" || request.ID != "side_question" || request.Message != prompt {
		t.Fatalf("want one literal prompt RPC, got %q", wire)
	}
}

func TestPiSideQuestionRejectsIncompleteOrUnsafeAnswers(t *testing.T) {
	t.Parallel()
	const complete = piStarted + piAnswer + piSettled
	for name, frames := range map[string]string{
		"no acceptance":        piAnswer + piSettled,
		"wrong request":        strings.Replace(complete, "side_question", "other", 1),
		"wrong command":        strings.Replace(complete, "prompt", "steer", 1),
		"handled":              strings.Replace(complete, "started", "handled", 1),
		"queued":               strings.Replace(complete, "started", "queued", 1),
		"rejected":             `{"type":"response","id":"side_question","command":"prompt","success":false,"error":"private"}` + "\n" + complete,
		"no answer":            piStarted + piSettled,
		"no settlement":        piStarted + piAnswer + `{"type":"agent_end"}`,
		"unknown cancellation": piStarted + piAnswer + `{"type":"agent_settled"}`,
		"null cancellation":    piStarted + piAnswer + `{"type":"agent_settled","aborted":null}`,
		"aborted":              strings.Replace(complete, "false", "true", 1),
		"truncated":            strings.Replace(complete, `"stop"`, `"length"`, 1),
		"last attempt failed":  piStarted + piAnswer + strings.Replace(piAnswer, `"stop"`, `"error"`, 1) + piSettled,
		"pending retry":        piStarted + piAnswer + `{"type":"auto_retry_start"}` + "\n" + piSettled,
		"tool turn":            piStarted + piAnswer + `{"type":"turn_end","toolResults":[{"role":"toolResult"}]}` + "\n" + piSettled,
		"malformed":            piStarted + piAnswer + "not json\n" + piSettled,
		"tool stop":            strings.Replace(complete, `"stop"`, `"toolUse"`, 1),
		"tool block":           strings.Replace(complete, `"thinking"`, `"toolCall"`, 1),
		"tool delta":           piStarted + `{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start"}}` + "\n" + piAnswer + piSettled,
		"tool execution":       piStarted + `{"type":"tool_execution_start"}` + "\n" + piAnswer + piSettled,
		"tool result":          piStarted + `{"type":"message_end","message":{"role":"toolResult"}}` + "\n" + piAnswer + piSettled,
		"blank":                strings.NewReplacer("the ", " ", "answer", " ").Replace(complete),
		"oversized answer":     strings.Replace(complete, "answer", strings.Repeat("x", protocol.SideQuestionAnswerMaxBytes), 1),
		"oversized frame":      strings.Repeat(" ", sideQuestionLineMax) + complete,
	} {
		got, err := askPiSideQuestion(io.Discard, strings.NewReader(frames), nil)
		if got != "" || err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: got %.80q, %v; want no answer and a safe error", name, got, err)
		}
	}
}

func TestPiSideQuestionWriteError(t *testing.T) {
	t.Parallel()
	reader, writer := io.Pipe()
	_ = reader.Close()
	if got, err := askPiSideQuestion(writer, strings.NewReader(piStarted+piAnswer+piSettled), nil); got != "" || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("got %q, %v; want no answer and the write error", got, err)
	}
}

func TestPiSideQuestionReadError(t *testing.T) {
	t.Parallel()
	out := io.MultiReader(strings.NewReader(piStarted+piAnswer), iotest.ErrReader(io.ErrUnexpectedEOF))
	if got, err := askPiSideQuestion(io.Discard, out, nil); got != "" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %q, %v; want no answer and the read error", got, err)
	}
}
