package coordcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "q.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func errorMessage(t *testing.T, raw string) string {
	t.Helper()
	env := decodeEnvelope(t, raw)
	if env.Error == nil {
		t.Fatalf("envelope %s has no error", raw)
	}
	return env.Error.Message
}

const pictureQuestion = `{"text": "Which chart?", "options": [
	{"id": "a", "label": "Daily bars", "pictures": [{"packet_id": "pkt-1", "artifact_id": "art-1", "viewport": "desktop", "caption": "Bars at 1440", "alt": "Seven bars"}]},
	{"id": "b", "label": "Weekly line"}],
	"pick": "a", "reason": "easier to read", "default": "a", "deadline_minutes": 30, "group": {"id": "charts", "name": "Weekly insights"}}`

// report --questions-file refuses a field it does not know, and trailing
// data, rather than dropping it, before anything reaches the socket.
func TestCLIQuestionsFileRefusesUnknownFields(t *testing.T) {
	s := newCLISocket(t, func(protocol.Request) protocol.Response {
		return protocol.Response{Result: json.RawMessage(`{}`)}
	})
	for _, tc := range []struct{ file, want string }{
		{`[{"text": "Ship?", "options": [{"id": "a", "label": "Ship", "picture": []}], "default": "a"}]`, `unknown field "picture"`},
		{`[{"text": "Ship?", "options": [{"id": "a", "label": "Ship"}], "default": "a", "deadline": 30}]`, `unknown field "deadline"`},
		{`[{"text": "Ship?", "options": [{"id": "a", "label": "Ship"}], "default": "a"}] []`, "after the list"},
		{`[{"text": "Ship?", "options": [{"id": "a", "label": "Ship"}], "default": "a", "replaces": "q-1"}]`, "replaces is not a question field; use ask --owner --replaces <question-id>"},
		{`[{"text": "Ship?", "options": [{"id": "a", "label": "Ship"}], "default": "a", "replaces": null}]`, "replaces is not a question field; use ask --owner --replaces <question-id>"},
		{`[{"text": "Ship?", "options": [{"id": "a", "label": "Ship", "pictures": [{"packet_id": "p", "artifact_id": "a", "viewport": "phone", "caption": "c", "alt": "a", "verified": false}]}], "default": "a"}]`, `"verified" is set by the server; leave it out`},
	} {
		code, raw := runCLI(t, s.path, []string{"report", "waiting", "--questions-file", writeFile(t, tc.file), "--idempotency-key", "k", "waiting on CI"}, "")
		if code == ExitOK || !strings.Contains(errorMessage(t, raw), tc.want) {
			t.Fatalf("questions file %s = code %d, %s; want %q", tc.file, code, raw, tc.want)
		}
	}
	code, raw := runCLI(t, s.path, []string{"report", "waiting", "--questions-file", writeFile(t, "["+pictureQuestion+"]"), "--idempotency-key", "k", "waiting on CI"}, "")
	if code != ExitOK {
		t.Fatalf("report with a picture question = code %d, %s", code, raw)
	}
	reqs := s.requests()
	var p protocol.CoordReportParams
	if len(reqs) != 1 || json.Unmarshal(reqs[0].Params, &p) != nil || len(p.Questions) != 1 ||
		p.Questions[0].Options[0].Pictures[0].ArtifactID != "art-1" || p.Questions[0].Group.Name != "Weekly insights" {
		t.Fatalf("requests = %+v, want one report carrying the picture question", reqs)
	}
}

// A questions file whose request passes the socket's line limit is
// refused with the request's size and the real limit, and nothing is sent.
func TestCLIQuestionsFileOverTheSocketLimit(t *testing.T) {
	s := newCLISocket(t, func(protocol.Request) protocol.Response {
		return protocol.Response{Result: json.RawMessage(`{}`)}
	})
	alt := strings.Repeat("x", protocol.CoordMaxPictureAltBytes-8)
	questions := make([]protocol.CoordQuestion, protocol.CoordMaxReportQuestions)
	for i := range questions {
		q := protocol.CoordQuestion{Text: fmt.Sprintf("Question %d?", i)}
		for o := range protocol.CoordMaxQuestionOptions {
			option := protocol.CoordQuestionOption{ID: fmt.Sprintf("o%d", o), Label: "Option"}
			for range protocol.CoordMaxOptionPictures {
				option.Pictures = append(option.Pictures, protocol.QuestionPicture{PacketID: "pkt-1", ArtifactID: "art-1", Viewport: "phone", Caption: "c", Alt: alt})
			}
			q.Options = append(q.Options, option)
		}
		questions[i] = q
	}
	raw, err := json.Marshal(questions)
	if err != nil {
		t.Fatal(err)
	}
	code, out := runCLI(t, s.path, []string{"report", "waiting", "--questions-file", writeFile(t, string(raw)), "--idempotency-key", "k", "waiting on CI"}, "")
	msg := errorMessage(t, out)
	if code == ExitOK || !strings.Contains(msg, "coord.report: the request is ") ||
		!strings.Contains(msg, fmt.Sprintf("bytes; the coordination socket takes at most %d bytes per request", protocol.CoordMaxRequestBytes)) {
		t.Fatalf("oversized report = code %d, %s", code, out)
	}
	if n := len(s.requests()); n != 0 {
		t.Fatalf("%d requests reached the socket, want none", n)
	}
}

// ask --owner --question-file sends the file's question, pictures and
// group included, with --replaces; it refuses unknown fields and the
// question flags beside it.
func TestCLIAskOwnerQuestionFile(t *testing.T) {
	s := newCLISocket(t, func(protocol.Request) protocol.Response {
		return protocol.Response{Result: json.RawMessage(`{"question_id":"q-1","version":2}`)}
	})
	file := writeFile(t, pictureQuestion)
	code, raw := runCLI(t, s.path, []string{"ask", "--owner", "--question-file", file, "--replaces", "q-1", "--idempotency-key", "k"}, "")
	if code != ExitOK || !strings.Contains(raw, `"version":2`) {
		t.Fatalf("ask --question-file = code %d, %s", code, raw)
	}
	reqs := s.requests()
	var p protocol.CoordAskParams
	if len(reqs) != 1 || reqs[0].Method != protocol.MethodCoordAsk || json.Unmarshal(reqs[0].Params, &p) != nil {
		t.Fatalf("requests = %+v, want one coord.ask", reqs)
	}
	pic := p.Options[0].Pictures
	if p.To != protocol.CoordAskOwner || p.Body != "Which chart?" || p.Replaces != "q-1" || p.Default != "a" || p.DeadlineMinutes != 30 ||
		p.Group == nil || p.Group.ID != "charts" || len(pic) != 1 || pic[0].Caption != "Bars at 1440" || pic[0].Alt != "Seven bars" || pic[0].Viewport != "desktop" {
		t.Fatalf("coord.ask params = %+v", p)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ask", "--owner", "--question-file", writeFile(t, `{"text": "Ship?", "options": [{"id": "a", "label": "Ship"}], "default": "a", "to": "owner"}`)}, `unknown field "to"`},
		{[]string{"ask", "--owner", "--question-file", writeFile(t, `{"text": "Ship?", "options": [{"id": "a", "label": "Ship"}], "default": "a", "replaces": ""}`)}, "use ask --owner --replaces <question-id>"},
		{[]string{"ask", "--owner", "--question-file", writeFile(t, `{"text": "Ship?", "options": [{"id": "a", "label": "Ship"}], "default": "a", "replaces": null}`)}, "use ask --owner --replaces <question-id>"},
		{[]string{"ask", "--owner", "--question-file", writeFile(t, `{"text": "Ship?", "options": [{"id": "a", "label": "Ship", "pictures": [{"packet_id": "p", "artifact_id": "a", "viewport": "phone", "caption": "c", "alt": "a", "digest": "sha256:0"}]}], "default": "a"}`)}, `"digest" is set by the server; leave it out`},
		{[]string{"ask", "--owner", "--question-file", file, "--replaces", ""}, "--replaces takes the id of your open question"},
		{[]string{"ask", "--owner", "--replaces=", "--body", "Ship?"}, "--replaces takes the id of your open question"},
		{[]string{"ask", "--withdraw", "q-1", "--question-file", file}, "ask --withdraw takes one question id and nothing else"},
		{[]string{"ask", "--withdraw", "q-1", "--replaces", "q-1"}, "ask --withdraw takes one question id and nothing else"},
		{[]string{"ask", "--owner", "--question-file", file, "--body", "Ship?"}, "--question-file replaces --body"},
		{[]string{"ask", "--owner", "--question-file", file, "--option", "a=Ship"}, "--question-file replaces --option"},
		{[]string{"ask", "--owner", "--question-file", file, "Ship?"}, "--question-file replaces the message body"},
		{[]string{"ask", "--to", "run-2", "--question-file", file}, "--question-file and --replaces go with --owner"},
		{[]string{"ask", "--to", "run-2", "--replaces", "q-1", "--body", "Ship?"}, "--question-file and --replaces go with --owner"},
		{[]string{"ask", "--owner", "--question-file", writeFile(t, `{"text": "Ship?", "options": [{"id": "a", "label": "Ship", "pictures": [{"packet_id": "p", "artifact_id": "a", "viewport": "tablet", "caption": "c", "alt": "a"}]}], "default": "a"}`)}, "viewport must be desktop or phone"},
	} {
		code, raw := runCLI(t, s.path, append(tc.args, "--idempotency-key", "k2"), "")
		if code == ExitOK || !strings.Contains(errorMessage(t, raw), tc.want) {
			t.Fatalf("%v = code %d, %s; want %q", tc.args, code, raw, tc.want)
		}
	}
	if n := len(s.requests()); n != 1 {
		t.Fatalf("%d requests, want only the first ask", n)
	}
}
