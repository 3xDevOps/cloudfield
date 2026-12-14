package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// TestEveryAccessMethodHasAFieldList: every method behind the option names
// the fields of its reply the assistant receives.
func TestEveryAccessMethodHasAFieldList(t *testing.T) {
	for method := range accessTiers {
		if shape, ok := fields[method]; !ok || len(shape.Fields) == 0 {
			t.Errorf("%s has no field list in fields", method)
		}
	}
}

// screenToken is shaped like a GitHub token; it is not one.
const screenToken = "ghp_TESTONLYnotarealtoken0123456789abcd"

// cannedReplies hold, per method of accessTiers, a reply with screenToken
// in every string value and key of its listed fields.
var cannedReplies = map[string]string{
	testRead: `{"title":"T ` + screenToken + `","items":[{"name":"` + screenToken + `.txt"}],"notes":{"` + screenToken + `":"x ` + screenToken + `"}}`,
}

// cannedCaller is fakeCaller, answering a method of cannedReplies with
// its reply.
type cannedCaller struct{ fakeCaller }

func (c *cannedCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	result, rpcErr := c.fakeCaller.Call(ctx, method, params)
	if reply, ok := cannedReplies[method]; ok {
		return json.RawMessage(reply), nil
	}
	return result, rpcErr
}

// TestEveryStringOfANewReadIsScreened: every method of accessTiers, given
// a reply with a token in every string and key of its listed fields,
// returns none of it through dispatch.
func TestEveryStringOfANewReadIsScreened(t *testing.T) {
	withTestRead(t)
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, RefuseAccess: allowReads}
	for method := range accessTiers {
		reply, ok := cannedReplies[method]
		if !ok || !strings.Contains(reply, screenToken) {
			t.Errorf("%s has no canned reply holding the token", method)
			continue
		}
		out, perr := s.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(`{}`)})
		if perr != nil || strings.Contains(string(out), "ghp_") || !strings.Contains(string(out), "[secret]") {
			t.Errorf("%s = %s, %v; want every token screened", method, out, perr)
		}
	}
}

// TestRawSocketCallIsScreened: a raw socket call, with no bridge, gets the
// screen: files.read of .env is refused before it reaches the server, and
// run.git.status returns no remote URL and no credential file.
func TestRawSocketCallIsScreened(t *testing.T) {
	t.Cleanup(AccessMethodForTest(protocol.MethodFilesRead, false, secretscreen.Shape{
		Fields: []string{"content", "truncated", "binary", "size", "revision"}, Files: secretscreen.Files{Read: "path"}}))
	t.Cleanup(AccessMethodForTest(protocol.MethodRunGitStatus, false, secretscreen.Shape{
		Fields: []string{"branch", "head", "detached", "unborn", "changes", "truncated", "upstream"}, Files: secretscreen.Files{List: "changes", Key: "path"}}))
	remote := "https://x-access-token:" + screenToken + "@github.com/acme/api.git"
	cannedReplies[protocol.MethodRunGitStatus] = `{"branch":"main","head":"abc","changes":[{"path":".env","status":"M"},{"path":"a.go","status":"M"}],` +
		`"remotes":[{"name":"origin","url":"` + remote + `"}],"output":{"stdout":"` + remote + `"},"upstream":{"remote":"origin","branch":"main"}}`
	t.Cleanup(func() { delete(cannedReplies, protocol.MethodRunGitStatus) })
	fc := &cannedCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, RefuseAccess: allowReads})
	err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, protocol.FilesReadParams{WorkspaceID: "ws-1", RunID: "run-1", Path: ".env"}, nil)
	if rpcCode(t, err) != protocol.CodeDenied || !strings.Contains(err.Error(), "credential file: not read") {
		t.Fatalf("files.read .env = %v, want it refused as a credential file", err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("files.read .env reached the server: %v", got)
	}
	var status map[string]any
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunGitStatus, protocol.RunIDParams{RunID: "run-1"}, &status); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(status)
	if _, ok := status["remotes"]; ok || strings.Contains(string(raw), "x-access-token") || strings.Contains(string(raw), "ghp_") ||
		strings.Contains(string(raw), ".env") || !strings.Contains(string(raw), "a.go") {
		t.Fatalf("run.git.status = %s, want no remote, no .env and a.go", raw)
	}
}
