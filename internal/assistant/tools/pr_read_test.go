package tools

import (
	"encoding/json"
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
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, RefuseAccess: allowReads}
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
