package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// signInsServer serves member.export and member.signins.export as a
// server would, and records each passphrase sent.
type signInsServer struct {
	mu       sync.Mutex
	sent     []string
	refuse   *protocol.Error
	slackErr string
	readable []byte
	sealed   []byte
}

func (s *signInsServer) replies() map[string]*fakeReply {
	sum := sha256.Sum256(s.readable)
	preview := protocol.MemberSignInsExportResult{
		SignIns: []protocol.MemberSignIn{
			{Agent: "claude", Login: "default", Kind: "subscription", Account: "max, ada@example.com", Moves: true, Dropped: 2},
			{Agent: "linear", Login: "default", Kind: "API key"},
		},
		LeftOut:       []portable.LeftOut{{Item: "copilot", Reason: "no list of its fields exists yet; sign in again on the other server"}},
		NeverIncluded: []string{"accounts teammates share with you", "workspace secrets", "the server's keys"},
	}
	return map[string]*fakeReply{
		protocol.MethodMemberExport: {result: protocol.MemberExportResult{Content: s.readable, Size: len(s.readable), SHA256: hex.EncodeToString(sum[:]),
			Sections: []string{portable.SectionNotes}, NeverIncluded: portable.NeverIncluded}},
		protocol.MethodMemberSignInsExport: {byParams: func(raw json.RawMessage) any {
			var p protocol.MemberSignInsExportParams
			_ = json.Unmarshal(raw, &p)
			if p.DryRun {
				return preview
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.sent = append(s.sent, p.Passphrase)
			if s.refuse != nil {
				return s.refuse
			}
			out := preview
			sealedSum := sha256.Sum256(s.sealed)
			out.Content, out.Size, out.SHA256 = s.sealed, len(s.sealed), hex.EncodeToString(sealedSum[:])
			out.SlackError = s.slackErr
			return out
		}},
	}
}

// typed answers readPassphrase with answers in turn.
func typed(t *testing.T, answers ...string) {
	t.Helper()
	old := readPassphrase
	t.Cleanup(func() { readPassphrase = old })
	readPassphrase = func(string) (string, error) {
		if len(answers) == 0 {
			t.Fatal("asked for a passphrase once too often")
		}
		a := answers[0]
		answers = answers[1:]
		return a, nil
	}
}

// --logins lists the sign-ins and their consequences before it asks for a
// passphrase, makes one on Enter and shows it on the terminal alone,
// writes the readable file byte for byte as without --logins and the
// encrypted one beside it with mode 0600, and writes nothing when the
// passphrase is refused. A Slack notice that failed is printed on its own
// line after the file is written. Outside a terminal no passphrase is read.
func TestExportLoginsWritesASecondEncryptedFile(t *testing.T) {
	srv := &signInsServer{readable: []byte("{\"format\": \"cloudfield-export\"}\n"), sealed: []byte("-----BEGIN AGE ENCRYPTED FILE-----\nfixture\n-----END AGE ENCRYPTED FILE-----\n")}
	dir := t.TempDir()
	readable := filepath.Join(dir, "export.json")
	sealed := filepath.Join(dir, "cloudfield-logins-"+time.Now().Format(time.DateOnly)+".age")

	typed(t, "")
	var out, tty bytes.Buffer
	if err := exportWithSignIns(fakeControlMethods(t, srv.replies()), &out, &tty, readable, protocol.MemberExportParams{}); err != nil {
		t.Fatal(err)
	}
	made := strings.TrimPrefix(strings.SplitN(tty.String(), "\n", 2)[0], "passphrase: ")
	if len(srv.sent) != 1 || srv.sent[0] != made || len(strings.Split(made, "-")) != 10 || strings.Contains(out.String(), made) {
		t.Fatalf("sent %q, terminal %q, output %q", srv.sent, tty.String(), out.String())
	}
	wantStart := "This writes your sign-ins to a second file, encrypted with a passphrase.\n" +
		"Anyone with that file and the passphrase can act as you at these services:\n" +
		"  claude   default    subscription, max, ada@example.com  MOVES\n" +
		"                      2 other fields of its file left out, never copied\n" +
		"  linear   default    API key  copy\n" +
		"left out         copilot: no list of its fields exists yet; sign in again on the other server\n" +
		"never included   accounts teammates share with you, workspace secrets, the server's keys\n" + signInsConsequences
	if !strings.HasPrefix(out.String(), wantStart) || !strings.HasSuffix(out.String(), "wrote "+sealed+" ("+strconv.Itoa(len(srv.sealed))+" bytes), encrypted; age -d opens it too\n"+
		"sha256 "+hexSum(srv.sealed)+"  "+filepath.Base(sealed)+"\n") {
		t.Fatalf("output =\n%s\nwant it to start\n%s", out.String(), wantStart)
	}
	if got, err := os.ReadFile(readable); err != nil || !bytes.Equal(got, srv.readable) {
		t.Fatalf("readable file = %q, %v", got, err)
	}
	if got, err := os.ReadFile(sealed); err != nil || !bytes.Equal(got, srv.sealed) {
		t.Fatalf("sign-ins file = %q, %v", got, err)
	}
	if info, err := os.Stat(sealed); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("sign-ins file mode = %v, %v; want 0600", info, err)
	}

	again := filepath.Join(t.TempDir(), "export.json")
	for _, refused := range []struct {
		answers []string
		want    string
	}{
		{[]string{"fourteen-chars"}, "a passphrase you type needs at least 15 characters"},
		{[]string{"made-up-passphrase-one", "made-up-passphrase-two"}, "the two passphrases differ; nothing was written"},
	} {
		typed(t, refused.answers...)
		err := exportWithSignIns(fakeControlMethods(t, srv.replies()), &bytes.Buffer{}, &bytes.Buffer{}, again, protocol.MemberExportParams{})
		if err == nil || !strings.HasPrefix(err.Error(), refused.want) || strings.Contains(err.Error(), refused.answers[0]) {
			t.Fatalf("answers %q = %v, want %q", refused.answers, err, refused.want)
		}
		if entries, _ := os.ReadDir(filepath.Dir(again)); len(entries) != 0 {
			t.Fatalf("a refused passphrase wrote %v", entries)
		}
	}

	const pass = "made-up-passphrase-typed"
	typed(t, pass, pass)
	srv.refuse = &protocol.Error{Code: protocol.CodeInternal, Message: "member.signins.export: no file was returned, since telling you of it failed: push service unreachable"}
	err := exportWithSignIns(fakeControlMethods(t, srv.replies()), &bytes.Buffer{}, &bytes.Buffer{}, again, protocol.MemberExportParams{})
	if err == nil || strings.Contains(err.Error(), pass) || !strings.HasSuffix(err.Error(), "; "+again+" was written, the sign-ins file was not") || srv.sent[len(srv.sent)-1] != pass {
		t.Fatalf("a refused export = %v, sent %q", err, srv.sent)
	}

	typed(t, pass, pass)
	srv.refuse, srv.slackErr = nil, "slack: chat.postMessage: made-up error"
	slackDir := t.TempDir()
	out.Reset()
	if err = exportWithSignIns(fakeControlMethods(t, srv.replies()), &out, &bytes.Buffer{}, filepath.Join(slackDir, "export.json"), protocol.MemberExportParams{}); err != nil ||
		!strings.HasSuffix(out.String(), "  "+filepath.Base(sealed)+"\nslack notice failed: slack: chat.postMessage: made-up error\n") {
		t.Fatalf("export while Slack fails = %v:\n%s", err, out.String())
	}
	if _, err = os.Stat(filepath.Join(slackDir, filepath.Base(sealed))); err != nil {
		t.Fatalf("export while Slack fails wrote no sign-ins file: %v", err)
	}

	typed(t)
	dry := filepath.Join(t.TempDir(), "export.json")
	out.Reset()
	if err = exportWithSignIns(fakeControlMethods(t, srv.replies()), &out, &bytes.Buffer{}, dry, protocol.MemberExportParams{DryRun: true}); err != nil ||
		!strings.HasSuffix(out.String(), "would write "+filepath.Join(filepath.Dir(dry), filepath.Base(sealed))+", encrypted; --dry-run wrote nothing\n") {
		t.Fatalf("dry run = %v:\n%s", err, out.String())
	}
	if entries, _ := os.ReadDir(filepath.Dir(dry)); len(entries) != 0 {
		t.Fatalf("a dry run wrote %v", entries)
	}

}

// The passphrase is read from a terminal alone, so a script cannot feed it.
func TestReadPassphraseRefusesAPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	if _, err = w.WriteString("made-up-passphrase-on-a-pipe\n"); err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = stdin }()
	if pass, err := readPassphrase("Passphrase: "); err == nil || pass != "" || !strings.Contains(err.Error(), "stdin is not one") {
		t.Fatalf("a passphrase on a pipe = %q, %v; want refused", pass, err)
	}
}

func hexSum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
