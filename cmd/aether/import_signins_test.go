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
		{Agent: "claude", Login: "default", Kind: "subscription", Account: "max, ada@example.com", Moves: true, Outcome: protocol.SignInWrite},
		{Agent: "claude", Login: "work", Kind: "subscription", Account: "team, ada@example.com, Work Org", Moves: true, Outcome: protocol.SignInAdd},
		{Agent: "codex", Login: "default", Kind: "API key", Outcome: protocol.SignInSkip, Reason: "you are signed in here; to import this one, sign out of it there first"},
		{Agent: "github", Login: "octo-test", Kind: "gh token", Outcome: protocol.SignInWrite},
		{Agent: "linear", Login: "default", Kind: "API key", Outcome: protocol.SignInSkip, Reason: "Linear keys are not imported yet; connect it in Settings, Connections, Linear"},
	}
	return map[string]*fakeReply{protocol.MethodMemberSignInsImport: {byParams: func(raw json.RawMessage) any {
		var p protocol.MemberSignInsImportParams
		_ = json.Unmarshal(raw, &p)
		s.mu.Lock()
		s.sent = append(s.sent, p)
		s.mu.Unlock()
		out := protocol.MemberSignInsImportResult{SHA256: "sha-test", Plan: "plan-test", ExportedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), Format: 1,
			SignIns: append([]protocol.MemberSignInImport(nil), signIns...)}
		if !p.DryRun {
			out.SignIns[3].Outcome, out.SignIns[3].Reason = protocol.SignInFailed, "this sign-in here changed since the preview, so it was left as it is; run the import again"
		}
		return out
	}}}
}

// cloudfield import --logins asks for the passphrase, prints the preview
// with what the file says of each account, and asks before it writes; the
// write carries the preview's plan and the same passphrase. Afterwards it
// names the logins that moved here and fails naming how many sign-ins
// failed.
func TestImportLoginsPreviewsThenWrites(t *testing.T) {
	const pass = "made-up-passphrase-for-this-test"
	srv := &importSignInsServer{}
	typed(t, pass)
	var out bytes.Buffer
	err := importSignIns(fakeControlMethods(t, srv.replies()), []byte("sealed-test"), false, false, strings.NewReader("y\n"), &out)
	wantPreview := "from: exported 2026-12-03, format 1, sha256 sha-test\n" +
		"claude   default    subscription; the file says max, ada@example.com  would write ~/.claude/.credentials.json; MOVES\n" +
		"claude   work       subscription; the file says team, ada@example.com, Work Org  would add as login \"work\", not shared; MOVES\n" +
		"codex    default    API key  would skip: you are signed in here; to import this one, sign out of it there first\n" +
		"github   octo-test  gh token  would write the github.com entry of ~/.config/gh/hosts.yml\n" +
		"linear   default    API key  would skip: Linear keys are not imported yet; connect it in Settings, Connections, Linear\n" +
		"Import only a file you made: a sign-in from someone else runs your sessions on their account.\n" +
		"Import 3 sign-ins? [y/N]: "
	wantDone := "claude   default    subscription; the file says max, ada@example.com  wrote ~/.claude/.credentials.json; MOVES\n" +
		"claude   work       subscription; the file says team, ada@example.com, Work Org  added as login \"work\", not shared; MOVES\n" +
		"codex    default    API key  skipped: you are signed in here; to import this one, sign out of it there first\n" +
		"github   octo-test  gh token  failed: this sign-in here changed since the preview, so it was left as it is; run the import again\n" +
		"linear   default    API key  skipped: Linear keys are not imported yet; connect it in Settings, Connections, Linear\n" +
		"wrote 2 sign-ins\n" +
		"moved here: claude default, claude work. The vendor replaces these at each refresh, so each works on one server at a time: stop using them on the old server.\n"
	if out.String() != wantPreview+wantDone {
		t.Fatalf("output =\n%s\nwant\n%s", out.String(), wantPreview+wantDone)
	}
	if err == nil || err.Error() != "1 sign-in of 5 failed; 2 written, 2 skipped" {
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

// With no home on this server every home sign-in is skipped, and the
// preview ends by counting them and saying what to do first.
func TestImportLoginsWithNoHomeSaysWhatToDo(t *testing.T) {
	reason := "you have no home on this server yet; it is made when you first start a session or your environment terminal here"
	srv := map[string]*fakeReply{protocol.MethodMemberSignInsImport: {byParams: func(json.RawMessage) any {
		return protocol.MemberSignInsImportResult{SHA256: "sha-test", Plan: "plan-test", ExportedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), Format: 1, NoHome: 2,
			SignIns: []protocol.MemberSignInImport{
				{Agent: "codex", Login: "default", Kind: "API key", Outcome: protocol.SignInSkip, Reason: reason},
				{Agent: "github", Login: "octo-test", Kind: "gh token", Outcome: protocol.SignInSkip, Reason: reason},
			}}
	}}}
	typed(t, "made-up-passphrase-for-this-test")
	var out bytes.Buffer
	if err := importSignIns(fakeControlMethods(t, srv), []byte("sealed-test"), false, false, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if want := "skipped 2 sign-ins: you have no home on this server yet; start a session or cloudfield terminal here, then import again\n"; !strings.Contains(out.String(), want) || !strings.HasSuffix(out.String(), "nothing was imported\n") {
		t.Fatalf("output =\n%s\nwant the no-home line and nothing imported", out.String())
	}
}

// --logins keeps a sign-in already here, so --overwrite is refused before
// the file is read.
func TestImportLoginsRefusesOverwrite(t *testing.T) {
	err := runImport([]string{filepath.Join(t.TempDir(), "absent.age"), "--logins", "--overwrite"})
	if err == nil || !strings.Contains(err.Error(), "--overwrite do not apply") {
		t.Fatalf("import --logins --overwrite = %v; want --overwrite refused", err)
	}
}

// A default login kept because the account is shared is counted after the
// preview with what to do.
func TestImportLoginsWithASharedAccountSaysWhatToDo(t *testing.T) {
	srv := map[string]*fakeReply{protocol.MethodMemberSignInsImport: {byParams: func(json.RawMessage) any {
		return protocol.MemberSignInsImportResult{SHA256: "sha-test", Plan: "plan-test", ExportedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), Format: 1, Shared: 1,
			SignIns: []protocol.MemberSignInImport{{Agent: "claude", Login: "default", Kind: "subscription", Outcome: protocol.SignInSkip, Reason: "your account is shared with 1 teammate"}}}
	}}}
	typed(t, "made-up-passphrase-for-this-test")
	var out bytes.Buffer
	if err := importSignIns(fakeControlMethods(t, srv), []byte("sealed-test"), false, false, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if want := "skipped 1 sign-in: your account is shared; stop sharing it (cloudfield account revoke <member-id>), then import again\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("output =\n%s\nwant the shared line", out.String())
	}
}
