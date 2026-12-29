package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// repliesCaller is fakeCaller, answering a method of replies with its
// reply.
type repliesCaller struct {
	fakeCaller
	replies map[string]string
}

func (c *repliesCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	result, rpcErr := c.fakeCaller.Call(ctx, method, params)
	if reply, ok := c.replies[method]; ok {
		return json.RawMessage(reply), nil
	}
	return result, rpcErr
}

// withCanned makes reply method's canned reply until the test ends.
func withCanned(t *testing.T, method, reply string) {
	t.Helper()
	saved, had := cannedReplies[method]
	cannedReplies[method] = reply
	t.Cleanup(func() {
		if had {
			cannedReplies[method] = saved
		} else {
			delete(cannedReplies, method)
		}
	})
}

func filesSocket(t *testing.T, replies map[string]string) (string, *repliesCaller) {
	t.Helper()
	c := &repliesCaller{replies: replies}
	return serveServer(t, &Server{Caller: c, Member: "m1", Access: true, AdmitRead: allowReads}), c
}

// TestATokenInAFilenameIsScreenedInTreeFindAndStatus: a token in a file's
// name reads [secret] in files.tree, files.find and run.git.status.
func TestATokenInAFilenameIsScreenedInTreeFindAndStatus(t *testing.T) {
	name := "dump-" + screenToken + ".txt"
	sock, _ := filesSocket(t, map[string]string{
		protocol.MethodFilesTree:    `{"entries":[{"name":"` + name + `","kind":"file","size":1}]}`,
		protocol.MethodFilesFind:    `{"paths":["logs/` + name + `"],"truncated":false}`,
		protocol.MethodRunGitStatus: `{"branch":"main","head":"abc","changes":[{"path":"logs/` + name + `","original_path":"` + name + `","index":"R","worktree":"."}]}`,
	})
	calls := map[string]any{
		protocol.MethodFilesTree:    protocol.FilesTreeParams{WorkspaceID: "ws-1", RunID: "run-1"},
		protocol.MethodFilesFind:    protocol.FilesFindParams{WorkspaceID: "ws-1", RunID: "run-1"},
		protocol.MethodRunGitStatus: protocol.RunGitStatusParams{RunID: "run-1"},
	}
	for method, params := range calls {
		var out json.RawMessage
		if err := coordtransport.Call(t.Context(), sock, method, params, &out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if strings.Contains(string(out), "ghp_") || !strings.Contains(string(out), "dump-[secret]") {
			t.Errorf("%s = %s, want the token in the name screened", method, out)
		}
	}
}

// TestEvidencePacketListsNoCredentialFile: run.evidence.get on the socket
// leaves credential files out of the packet's changed files.
func TestEvidencePacketListsNoCredentialFile(t *testing.T) {
	sock, _ := filesSocket(t, map[string]string{protocol.MethodRunEvidenceGet: `{"packet":{"id":"ev-1","run_id":"run-1",` +
		`"changed_files":[{"path":"src/app.go","status":"M"},{"path":"config/.env.example","status":"A"},{"path":"certs/server.pem","status":"A"},{"path":"x/.ssh/config","status":"A"}]}}`})
	var out json.RawMessage
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunEvidenceGet, protocol.RunEvidenceGetParams{WorkspaceID: "ws-1", PacketID: "ev-1"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "src/app.go") || strings.Contains(string(out), ".env") || strings.Contains(string(out), ".pem") || strings.Contains(string(out), ".ssh") {
		t.Fatalf("run.evidence.get = %s, want src/app.go and no credential file", out)
	}
}

// TestGitStatusCarriesNoRemoteURL: run.git.status on the socket returns
// the branch and upstream name, never a remote's URL, the command's output
// or the account it ran as.
func TestGitStatusCarriesNoRemoteURL(t *testing.T) {
	remote := "https://x-access-token:" + screenToken + "@github.com/acme/api.git"
	sock, _ := filesSocket(t, map[string]string{protocol.MethodRunGitStatus: `{"branch":"main","head":"abc","changes":[],` +
		`"remotes":[{"name":"origin","fetch_urls":["` + remote + `"],"push_urls":["` + remote + `"]}],` +
		`"output":{"stdout":"` + remote + `"},"account_name":"Ada","identity":"ada@example.test","upstream":{"remote":"origin","branch":"main"}}`})
	var status map[string]any
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunGitStatus, protocol.RunGitStatusParams{RunID: "run-1"}, &status); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(status)
	for _, gone := range []string{"remotes", "output", "account_name", "identity"} {
		if _, ok := status[gone]; ok {
			t.Errorf("run.git.status = %s, want no %s", raw, gone)
		}
	}
	if strings.Contains(string(raw), "github.com") || strings.Contains(string(raw), "x-access-token") ||
		!strings.Contains(string(raw), `"upstream":{"branch":"main","remote":"origin"}`) {
		t.Fatalf("run.git.status = %s, want no remote URL and the upstream", raw)
	}
}

// TestFilesSearchIsNotReachable: files.search is not served on the socket,
// with assistant-access on, and reaches no handler.
func TestFilesSearchIsNotReachable(t *testing.T) {
	sock, c := filesSocket(t, nil)
	err := coordtransport.Call(t.Context(), sock, protocol.MethodFilesSearch, protocol.FilesSearchParams{WorkspaceID: "ws-1", Query: "TOKEN"}, nil)
	if rpcCode(t, err) != protocol.CodeMethodNotFound {
		t.Fatalf("files.search = %v, want method not found", err)
	}
	if got := c.called(); len(got) != 0 {
		t.Fatalf("files.search reached the server: %v", got)
	}
}
