package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// importSignInsServer serves member.signins.import as a server would, and
// records each call's params.
type importSignInsServer struct {
	mu   sync.Mutex
	sent []protocol.MemberSignInsImportParams
}

func (s *importSignInsServer) replies() map[string]*fakeReply {
	signIns := []protocol.MemberSignInImport{
		{Agent: "claude", Login: "imported", Kind: "subscription", Account: "max, ada@example.com", Moves: true, Outcome: protocol.SignInAdd},
		{Agent: "claude", Login: "work", Kind: "subscription", Account: "team, ada@example.com, Work Org", Moves: true, Outcome: protocol.SignInAdd},
		{Agent: "codex", Login: "default", Kind: "API key", Outcome: protocol.SignInSkip, Reason: "sign in again here: in cloudfield terminal, run codex login --with-api-key, which reads the key from stdin"},
		{Agent: "github", Login: "octo-test", Kind: "gh token", Outcome: protocol.SignInSkip, Reason: "sign in again here: run cloudfield github connect"},
		{Agent: "linear", Login: "default", Kind: "API key", Outcome: protocol.SignInSkip, Reason: "Linear keys are not imported yet; connect it in Settings, Connections, Linear"},
	}
	return map[string]*fakeReply{protocol.MethodMemberSignInsImport: {byParams: func(raw json.RawMessage) any {
		var p protocol.MemberSignInsImportParams
		_ = json.Unmarshal(raw, &p)
		s.mu.Lock()
		s.sent = append(s.sent, p)
		s.mu.Unlock()
		out := protocol.MemberSignInsImportResult{SHA256: "sha-test", Plan: "plan-test", ExportedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), Format: 1,
			SignIns: append([]protocol.MemberSignInImport(nil), signIns...), SignInAgain: []string{"codex", "github"}}
		if !p.DryRun {
			out.SignIns[1].Outcome, out.SignIns[1].Reason = protocol.SignInFailed, "the name \"work\" was taken meanwhile; nothing was added"
		}
		return out
	}}}
}

// cloudfield import --logins asks for the passphrase, prints the preview
// with what the file says of each account and the agents to sign in again,
// and asks before it adds; the write carries the preview's plan and the
// same passphrase. Afterwards it names the logins it added, those that
// moved here and the agents to sign in again, and fails naming how many
// sign-ins failed.
func TestImportLoginsPreviewsThenAdds(t *testing.T) {
	const pass = "made-up-passphrase-for-this-test"
	srv := &importSignInsServer{}
	typed(t, pass)
	var out bytes.Buffer
	err := importSignIns(fakeControlMethods(t, srv.replies()), []byte("sealed-test"), false, false, strings.NewReader("y\n"), &out)
	wantPreview := "from: exported 2026-12-03, format 1, sha256 sha-test\n" +
		"claude   imported   subscription; the file says max, ada@example.com  would add as login \"imported\", not shared; MOVES\n" +
		"claude   work       subscription; the file says team, ada@example.com, Work Org  would add as login \"work\", not shared; MOVES\n" +
		"codex    default    API key  would skip: sign in again here: in cloudfield terminal, run codex login --with-api-key, which reads the key from stdin\n" +
		"github   octo-test  gh token  would skip: sign in again here: run cloudfield github connect\n" +
		"linear   default    API key  would skip: Linear keys are not imported yet; connect it in Settings, Connections, Linear\n" +
		"sign in again here: codex, github\n" +
		"Import only a file you made: a sign-in from someone else runs your sessions on their account.\n" +
		"Import 2 sign-ins? [y/N]: "
	wantDone := "claude   imported   subscription; the file says max, ada@example.com  added as login \"imported\", not shared; MOVES\n" +
		"claude   work       subscription; the file says team, ada@example.com, Work Org  failed: the name \"work\" was taken meanwhile; nothing was added\n" +
		"codex    default    API key  skipped: sign in again here: in cloudfield terminal, run codex login --with-api-key, which reads the key from stdin\n" +
		"github   octo-test  gh token  skipped: sign in again here: run cloudfield github connect\n" +
		"linear   default    API key  skipped: Linear keys are not imported yet; connect it in Settings, Connections, Linear\n" +
		"added as logins: imported (claude)\n" +
		"moved here: claude imported. The vendor replaces these at each refresh, so each works on one server at a time: stop using them on the old server.\n" +
		"sign in again here: codex, github\n"
	if out.String() != wantPreview+wantDone {
		t.Fatalf("output =\n%s\nwant\n%s", out.String(), wantPreview+wantDone)
	}
	if err == nil || err.Error() != "1 sign-in of 5 failed; 1 added, 3 skipped" {
		t.Fatalf("err = %v, want the failed sign-in counted", err)
	}
	if len(srv.sent) != 2 || !srv.sent[0].DryRun || srv.sent[1].DryRun || srv.sent[1].Plan != "plan-test" || srv.sent[1].Passphrase != pass || string(srv.sent[1].Content) != "sealed-test" {
		t.Fatalf("sent %+v, want a preview then the write with its plan", srv.sent)
	}

	for name, run := range map[string]func(*importSignInsServer) error{
		"no": func(s *importSignInsServer) error {
			return importSignIns(fakeControlMethods(t, s.replies()), nil, false, false, strings.NewReader("n\n"), &bytes.Buffer{})
		},
		"--dry-run": func(s *importSignInsServer) error {
			return importSignIns(fakeControlMethods(t, s.replies()), nil, true, false, strings.NewReader("y\n"), &bytes.Buffer{})
		},
	} {
		s := &importSignInsServer{}
		typed(t, pass)
		_ = run(s)
		if len(s.sent) != 1 || !s.sent[0].DryRun {
			t.Fatalf("%s: sent %+v, want the preview alone", name, s.sent)
		}
	}
}

// --logins only adds logins, so --overwrite is refused before the file is
// read.
func TestImportLoginsRefusesOverwrite(t *testing.T) {
	err := runImport([]string{filepath.Join(t.TempDir(), "absent.age"), "--logins", "--overwrite"})
	if err == nil || !strings.Contains(err.Error(), "--overwrite do not apply") {
		t.Fatalf("import --logins --overwrite = %v; want --overwrite refused", err)
	}
}
