package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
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
