package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestPRDetailsDropsCredentialFiles: pr.details lists no file the files
// rule matches, at any depth, and keeps the others.
func TestPRDetailsDropsCredentialFiles(t *testing.T) {
	saved := cannedReplies[protocol.MethodPRDetails]
	cannedReplies[protocol.MethodPRDetails] = `{"repository":"acme/app","number":7,"files":[{"path":"deploy/.env.production","status":"added"},` +
		`{"path":"certs/server.key","status":"added"},{"path":"src/main.go","status":"modified"}],"read_as":"octocat","account":"you"}`
	t.Cleanup(func() { cannedReplies[protocol.MethodPRDetails] = saved })
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	out, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodPRDetails, Params: json.RawMessage(`{"repository":"acme/app","number":7,"files":true}`)})
	if perr != nil {
		t.Fatal(perr)
	}
	var res protocol.PRDetailsResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || res.Files[0].Path != "src/main.go" || res.ReadAs != "octocat" {
		t.Fatalf("pr.details = %s; want only src/main.go listed", out)
	}
}

// TestACheckNamedWithASecretWordKeepsItsResult: a check whose name holds a
// secret word reads as the other checks do, in pr.details and
// pr.check_log.
func TestACheckNamedWithASecretWordKeepsItsResult(t *testing.T) {
	details, err := json.Marshal(protocol.PRDetailsResult{Repository: "acme/app", Number: 7, ReadAs: "octocat", Account: "you",
		Checks: []protocol.PRCheckRun{{ID: 11, Name: "auth-tests", Status: "completed", Conclusion: "failure", App: "GitHub Actions"}}})
	if err != nil {
		t.Fatal(err)
	}
	checkLog, err := json.Marshal(protocol.PRCheckLogResult{Repository: "acme/app", Number: 7, CheckRunID: 11, Name: "session-tests",
		Status: "completed", Conclusion: "failure", App: "GitHub Actions", Annotations: []protocol.PRAnnotation{{Path: "src/main.go", StartLine: 3, Message: "boom"}},
		LogTail: "FAIL TestLogin\n", ReadAs: "octocat", Account: "you"})
	if err != nil {
		t.Fatal(err)
	}
	for method, reply := range map[string][]byte{protocol.MethodPRDetails: details, protocol.MethodPRCheckLog: checkLog} {
		saved := cannedReplies[method]
		cannedReplies[method] = string(reply)
		t.Cleanup(func() { cannedReplies[method] = saved })
	}
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	out, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodPRDetails, Params: json.RawMessage(`{"repository":"acme/app","number":7}`)})
	if perr != nil {
		t.Fatal(perr)
	}
	var d protocol.PRDetailsResult
	if err := json.Unmarshal(out, &d); err != nil || len(d.Checks) != 1 || d.Checks[0].Name != "auth-tests" || d.Checks[0].Conclusion != "failure" {
		t.Fatalf("pr.details = %s, %v; want the check's name and conclusion", out, err)
	}
	out, perr = s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodPRCheckLog, Params: json.RawMessage(`{"repository":"acme/app","number":7,"check_run_id":11}`)})
	if perr != nil {
		t.Fatal(perr)
	}
	var l protocol.PRCheckLogResult
	if err := json.Unmarshal(out, &l); err != nil || l.Name != "session-tests" || l.LogTail != "FAIL TestLogin\n" || len(l.Annotations) != 1 || l.ReadAs != "octocat" {
		t.Fatalf("pr.check_log = %s, %v; want the check's name, log and annotation", out, err)
	}
}

// TestCheckLogTailIsScreened: a token printed in a check's log tail, or in
// its summary or an annotation, reads [secret], and a credential file's
// annotation is dropped.
func TestCheckLogTailIsScreened(t *testing.T) {
	saved := cannedReplies[protocol.MethodPRCheckLog]
	cannedReplies[protocol.MethodPRCheckLog] = `{"repository":"acme/app","number":7,"check_run_id":11,"summary":"token ` + screenToken + `",` +
		`"annotations":[{"path":"deploy/.env","start_line":1,"message":"x"},{"path":"src/main.go","start_line":3,"message":"saw ` + screenToken + `"}],` +
		`"log_tail":"step 1\nexport GITHUB_TOKEN=` + screenToken + `\nFAIL TestLogin\n","read_as":"octocat","account":"you"}`
	t.Cleanup(func() { cannedReplies[protocol.MethodPRCheckLog] = saved })
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	out, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodPRCheckLog, Params: json.RawMessage(`{"repository":"acme/app","number":7,"check_run_id":11}`)})
	if perr != nil {
		t.Fatal(perr)
	}
	var res protocol.PRCheckLogResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), screenToken) || !strings.Contains(res.LogTail, "FAIL TestLogin") || !strings.Contains(res.LogTail, "[secret]") ||
		len(res.Annotations) != 1 || res.Annotations[0].Path != "src/main.go" {
		t.Fatalf("pr.check_log = %s; want the token screened and only src/main.go's annotation", out)
	}
}
