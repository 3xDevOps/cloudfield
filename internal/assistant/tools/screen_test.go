package tools

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// TestEveryAccessMethodHasAFieldList: every method behind the option names
// the fields of its reply the assistant receives; a write whose reply is
// empty names its params.
func TestEveryAccessMethodHasAFieldList(t *testing.T) {
	for method, tier := range accessTiers {
		if shape, ok := fields[method]; !ok || len(shape.Fields) == 0 && (tier == tierRead || shape.Params == nil) {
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
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads}
	for method, tier := range accessTiers {
		if tier != tierRead {
			continue
		}
		reply, ok := cannedReplies[method]
		if !ok || !strings.Contains(reply, screenToken) {
			t.Errorf("%s has no canned reply holding the token", method)
			continue
		}
		out, perr, _ := s.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(`{}`)})
		if perr != nil || strings.Contains(string(out), "ghp_") || !strings.Contains(string(out), "[secret]") {
			t.Errorf("%s = %s, %v; want every token screened", method, out, perr)
		}
	}
}

// TestEveryDailyWriteIsScreened: a method behind assistant-actions is not
// served with the option off; with it on, its params pass the params
// screen before any card, and the reply of its write, every field its
// shape keeps holding a token, reaches the assistant screened.
func TestEveryDailyWriteIsScreened(t *testing.T) {
	off := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	on := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads}
	for method := range dailyMethods {
		if _, perr, _ := off.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(`{}`)}); perr == nil || perr.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s with actions off = %v, want method not found", method, perr)
		}
		if _, perr, _ := on.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(`{"not_a_param":"x"}`)}); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("%s with a field its params lack = %v, want refused by the params screen", method, perr)
		}
		shape := fields[method]
		if len(shape.Fields) == 0 {
			continue
		}
		reply := map[string]any{}
		for _, path := range shape.Fields {
			tokenAt(reply, strings.Split(path, "."))
		}
		raw, _ := json.Marshal(reply)
		out, perr, _ := screenReply(method, shape, json.RawMessage(`{}`), raw, nil)
		if perr != nil || strings.Contains(string(out), "ghp_") || !strings.Contains(string(out), "[secret]") {
			t.Errorf("%s reply %s = %s, %v; want every token screened", method, raw, out, perr)
		}
	}
}

// tokenAt sets the field at path of m to screenToken, inside the first
// item of a list for each part ending in [].
func tokenAt(m map[string]any, path []string) {
	name, list := strings.CutSuffix(path[0], "[]")
	if len(path) == 1 {
		m[name] = any(screenToken)
		if list {
			m[name] = []any{screenToken}
		}
		return
	}
	next := map[string]any{}
	if items, ok := m[name].([]any); ok && list {
		next = items[0].(map[string]any)
	} else if have, ok := m[name].(map[string]any); ok {
		next = have
	}
	m[name] = next
	if list {
		m[name] = []any{next}
	}
	tokenAt(next, path[1:])
}

// TestRawSocketCallIsScreened: a raw socket call, with no bridge, gets the
// screen: files.read of .env is refused before it reaches the server, and
// run.git.status returns no remote URL and no credential file.
func TestRawSocketCallIsScreened(t *testing.T) {
	t.Cleanup(AccessMethodForTest(protocol.MethodFilesRead, false, secretscreen.Shape{Params: protocol.FilesReadParams{},
		Fields: []string{"content", "truncated", "binary", "size", "revision"}, Files: secretscreen.Files{Read: "path"}}))
	t.Cleanup(AccessMethodForTest(protocol.MethodRunGitStatus, false, secretscreen.Shape{Params: protocol.RunIDParams{},
		Fields: []string{"branch", "head", "detached", "unborn", "changes", "truncated", "upstream"}, Files: secretscreen.Files{List: "changes", Keys: []string{"path", "original_path"}}}))
	remote := "https://x-access-token:" + screenToken + "@github.com/acme/api.git"
	cannedReplies[protocol.MethodRunGitStatus] = `{"branch":"main","head":"abc","changes":[{"path":".env","status":"M"},{"path":"a.go","status":"M"}],` +
		`"remotes":[{"name":"origin","url":"` + remote + `"}],"output":{"stdout":"` + remote + `"},"upstream":{"remote":"origin","branch":"main"}}`
	t.Cleanup(func() { delete(cannedReplies, protocol.MethodRunGitStatus) })
	fc := &cannedCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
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

// TestScreenJudgesTheParamsTheHandlerDecodes: a key that differs from the
// files rule's only in case is the one the handler decodes, so the rule
// judges that one: files.read of .env named by PATH is refused before it
// reaches the server, and files.tree of .ssh named by Path drops config.
func TestScreenJudgesTheParamsTheHandlerDecodes(t *testing.T) {
	t.Cleanup(AccessMethodForTest(protocol.MethodFilesRead, false, secretscreen.Shape{Params: protocol.FilesReadParams{},
		Fields: []string{"content"}, Files: secretscreen.Files{Read: "path"}}))
	t.Cleanup(AccessMethodForTest(protocol.MethodFilesTree, false, secretscreen.Shape{Params: protocol.FilesTreeParams{},
		Fields: []string{"entries"}, Files: secretscreen.Files{List: "entries", Keys: []string{"name"}, Dir: "path"}}))
	cannedReplies[protocol.MethodFilesTree] = `{"entries":[{"name":"config"},{"name":"id_ed25519.pub"}]}`
	t.Cleanup(func() { delete(cannedReplies, protocol.MethodFilesTree) })
	fc := &cannedCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
	read := json.RawMessage(`{"workspace_id":"ws-1","run_id":"run-1","path":"README.md","PATH":".env"}`)
	err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, read, nil)
	if err == nil || !strings.Contains(err.Error(), "credential file: not read") {
		t.Fatalf("files.read naming .env by PATH = %v, want it refused as a credential file", err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("files.read naming .env by PATH reached the server: %v", got)
	}
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodFilesRead, json.RawMessage(`{"workspace_id":"ws-1","path":"a.go","dir":".ssh"}`), nil); rpcCode(t, err) != protocol.CodeInvalidParams {
		t.Fatalf("files.read with a field it does not take = %v, want invalid params", err)
	}
	var tree map[string]any
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodFilesTree, json.RawMessage(`{"workspace_id":"ws-1","Path":".ssh"}`), &tree); err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(tree); strings.Contains(string(raw), `"config"`) || !strings.Contains(string(raw), "id_ed25519.pub") {
		t.Fatalf("files.tree of .ssh named by Path = %s, want only the public key", raw)
	}
}

// errorCaller answers every call with err.
type errorCaller struct{ err *protocol.Error }

func (c errorCaller) Call(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
	return nil, c.err
}

// countMarks counts the conversation marks s's reads make.
func countMarks(s *Server) *atomic.Int32 {
	var n atomic.Int32
	s.AdmitRead = func(context.Context, string) (func(), *protocol.Error) { return func() { n.Add(1) }, nil }
	return &n
}

// TestAReadsErrorIsScreenedAndMarks: an error a read returns, which can
// carry outside text such as git's, passes the text rule, and marks the
// conversation, since the assistant receives it.
func TestAReadsErrorIsScreenedAndMarks(t *testing.T) {
	withTestRead(t)
	s := &Server{Caller: errorCaller{&protocol.Error{Code: protocol.CodeInternal, Message: "git: fatal: https://x:" + screenToken + "@h/r " + screenToken,
		Data: json.RawMessage(`{"stderr":"` + screenToken + `"}`)}}, Member: "m1", Access: true, AdmitRead: allowReads}
	marks := countMarks(s)
	_, perr, received := s.dispatch(t.Context(), protocol.Request{Method: testRead, Params: json.RawMessage(`{}`)})
	received()
	if perr == nil || strings.Contains(perr.Message, "ghp_") || strings.Contains(string(perr.Data), "ghp_") {
		t.Fatalf("error of a read = %+v, want it screened", perr)
	}
	if marks.Load() != 1 {
		t.Fatalf("marks after a read's error = %d, want 1", marks.Load())
	}
}

// TestAReadTheScreenRefusesDoesNotMark: a read whose reply the screen
// refuses whole gives the assistant no text the read returned, so it does
// not mark the conversation.
func TestAReadTheScreenRefusesDoesNotMark(t *testing.T) {
	t.Cleanup(AccessMethodForTest(protocol.MethodFilesRead, false, secretscreen.Shape{Params: protocol.FilesReadParams{},
		Fields: []string{"content", "truncated"}, Files: secretscreen.Files{Read: "path"}}))
	cannedReplies[protocol.MethodFilesRead] = `{"content":"plain","truncated":true}`
	t.Cleanup(func() { delete(cannedReplies, protocol.MethodFilesRead) })
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	marks := countMarks(s)
	_, perr, received := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodFilesRead, Params: json.RawMessage(`{"workspace_id":"ws-1","path":"big.log"}`)})
	received()
	if perr == nil || marks.Load() != 0 {
		t.Fatalf("truncated read = %v with %d marks, want it refused and no mark", perr, marks.Load())
	}
}

// TestAMethodWithNoFieldListReturnsNothing: a method of accessTiers with
// no field list fails closed.
func TestAMethodWithNoFieldListReturnsNothing(t *testing.T) {
	t.Cleanup(AccessMethodForTest("test.bare", false, secretscreen.Shape{}))
	cannedReplies["test.bare"] = `{"content":"x","extra":"y"}`
	t.Cleanup(func() { delete(cannedReplies, "test.bare") })
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}
	if out, perr, _ := s.dispatch(t.Context(), protocol.Request{Method: "test.bare", Params: json.RawMessage(`{}`)}); perr == nil {
		t.Fatalf("a method with no field list = %s, want it refused", out)
	}
}

// heldCaller answers testRead once release closes, after it sends on
// entered, whatever became of the call meanwhile.
type heldCaller struct{ entered, release chan struct{} }

func (c heldCaller) Call(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
	c.entered <- struct{}{}
	<-c.release
	return json.RawMessage(`{"title":"outside text"}`), nil
}

// TestAReadWhoseCallerLeftDoesNotMark: a read whose caller hung up before
// its reply was written gives the assistant nothing, so it does not mark
// the conversation; one whose reply was written does.
func TestAReadWhoseCallerLeftDoesNotMark(t *testing.T) {
	withTestRead(t)
	held := heldCaller{entered: make(chan struct{}, 1), release: make(chan struct{})}
	s := &Server{Caller: held, Member: "m1", Access: true}
	marks := countMarks(s)
	ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "a.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if serveErr := s.Serve(ctx, ln); serveErr != nil {
			t.Errorf("Serve: %v", serveErr)
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() { close(held.release) })
		cancel()
		<-done
	}
	t.Cleanup(stop)

	conn, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"` + testRead + `","params":{}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the read did not reach the server")
	}
	_ = conn.Close()
	stop()
	if n := marks.Load(); n != 0 {
		t.Fatalf("marks after a read whose caller left = %d, want 0", n)
	}

	sock := serveServer(t, &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: s.AdmitRead})
	if err = coordtransport.Call(t.Context(), sock, testRead, struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	if n := marks.Load(); n != 1 {
		t.Fatalf("marks after a read whose reply was written = %d, want 1", n)
	}
}
