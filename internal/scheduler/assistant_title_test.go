package scheduler

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	titledSession = "0b7f5a52-3f43-4c39-9d7c-5c1fbd3f6c01"
	resetSession  = "6e1d0c2a-9a65-4f0e-8a51-0d4b0f0e7a22"
)

func titleLine(session string) string {
	return `{"type":"custom-title","customTitle":"Cloudfield Assistant","sessionId":"` + session + `"}` + "\n"
}

// TestRecordAssistantTitleTitlesEachClaudeSessionOnce: with the sandbox on,
// a new Claude Code session's transcript starts with its title line, a
// restored one without a title gets it appended once, and a session after a
// reset has its own.
func TestRecordAssistantTitleTitlesEachClaudeSessionOnce(t *testing.T) {
	t.Parallel()
	dir := assistantTempDir(t)
	e := newTestEnv(t, func(c *Config) {
		c.AssistantDir = dir
		c.AssistantSandbox = true
	})
	member := e.member.ID
	projects := filepath.Join(AssistantHomeDir(dir, member), ".claude", "projects", "-assistant")
	transcript := func(session string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(projects, session+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	record := func(session string) {
		t.Helper()
		if err := e.sched.RecordAssistantTitle(member, "claude", session); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(AssistantHomeDir(dir, member), 0o755); err != nil {
		t.Fatal(err)
	}

	record(titledSession)
	record(titledSession)
	if got := transcript(titledSession); got != titleLine(titledSession) {
		t.Errorf("new session transcript = %q, want only %q", got, titleLine(titledSession))
	}
	info, err := os.Stat(filepath.Join(projects, titledSession+".jsonl"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("transcript mode = %v (%v), want 0600", info.Mode(), err)
	}

	restored := `{"type":"user","sessionId":"` + resetSession + `"}` + "\n" + strings.Repeat("x", 70<<10)
	if err = os.WriteFile(filepath.Join(projects, resetSession+".jsonl"), []byte(restored), 0o600); err != nil {
		t.Fatal(err)
	}
	record(resetSession)
	record(resetSession)
	if got, want := transcript(resetSession), restored+"\n"+titleLine(resetSession); got != want {
		t.Errorf("restored transcript ends %q, want the title on a line of its own once", got[max(0, len(got)-200):])
	}

	if got := transcript(titledSession); got != titleLine(titledSession) {
		t.Errorf("another session's title changed the first transcript to %q", got)
	}

	if err = e.sched.RecordAssistantTitle(member, "claude", "../"+titledSession); err == nil {
		t.Error("a session id that is not a UUID was accepted")
	}
}

// TestRecordAssistantTitleKeepsTheTitleWhereClaudeReadsIt: a transcript
// whose title line lies in neither its first nor its last 64 KiB, the parts
// claude-agent-sdk reads for the title, gets a fresh one at its end; one
// titled in either part is left as it is.
func TestRecordAssistantTitleKeepsTheTitleWhereClaudeReadsIt(t *testing.T) {
	t.Parallel()
	pad := strings.Repeat(`{"type":"user","message":"`+strings.Repeat("x", 1000)+`"}`+"\n", 70)
	title := titleLine(titledSession)
	for name, c := range map[string]struct {
		transcript string
		appended   bool
	}{
		"middle": {pad + title + pad, true},
		"head":   {title + pad + pad, false},
		"tail":   {pad + pad + title, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := assistantTempDir(t)
			e := newTestEnv(t, func(cfg *Config) {
				cfg.AssistantDir = dir
				cfg.AssistantSandbox = true
			})
			projects := filepath.Join(AssistantHomeDir(dir, e.member.ID), ".claude", "projects", "-assistant")
			if err := os.MkdirAll(projects, 0o700); err != nil {
				t.Fatal(err)
			}
			at := filepath.Join(projects, titledSession+".jsonl")
			if err := os.WriteFile(at, []byte(c.transcript), 0o600); err != nil {
				t.Fatal(err)
			}
			want := c.transcript
			if c.appended {
				want += title
			}
			for range 2 {
				if err := e.sched.RecordAssistantTitle(e.member.ID, "claude", titledSession); err != nil {
					t.Fatal(err)
				}
			}
			if b, err := os.ReadFile(at); err != nil || string(b) != want {
				t.Errorf("the transcript (%v) is %d bytes ending %q, want %d bytes ending %q", err, len(b), b[max(0, len(b)-120):], len(want), want[len(want)-120:])
			}
		})
	}
}

// TestRecordAssistantTitleWritesNothingOutsideTheClaudeSandbox: with the
// sandbox off, or for Codex, the home gets no transcript.
func TestRecordAssistantTitleWritesNothingOutsideTheClaudeSandbox(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		sandbox bool
		agent   string
	}{"sandbox off": {false, "claude"}, "codex": {true, "codex"}} {
		t.Run(name, func(t *testing.T) {
			dir := assistantTempDir(t)
			e := newTestEnv(t, func(cfg *Config) {
				cfg.AssistantDir = dir
				cfg.AssistantSandbox = c.sandbox
			})
			home := AssistantHomeDir(dir, e.member.ID)
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := e.sched.RecordAssistantTitle(e.member.ID, c.agent, titledSession); err != nil {
				t.Fatal(err)
			}
			if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
				t.Errorf("home holds %v (%v), want nothing", entries, err)
			}
		})
	}
}

// TestRecordAssistantTitleRefusesATranscriptThatIsNotAFile: a FIFO or a
// symlink at the transcript's path refuses the start at once, and the
// symlink's target is left as it was.
func TestRecordAssistantTitleRefusesATranscriptThatIsNotAFile(t *testing.T) {
	t.Parallel()
	for name, plant := range map[string]func(at string) error{
		"fifo":    func(at string) error { return syscall.Mkfifo(at, 0o600) },
		"symlink": func(at string) error { return os.Symlink("../../target", at) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := assistantTempDir(t)
			e := newTestEnv(t, func(c *Config) {
				c.AssistantDir = dir
				c.AssistantSandbox = true
			})
			home := AssistantHomeDir(dir, e.member.ID)
			projects := filepath.Join(home, ".claude", "projects", "-assistant")
			if err := os.MkdirAll(projects, 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(home, ".claude", "target")
			if err := os.WriteFile(target, []byte("kept"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := plant(filepath.Join(projects, titledSession+".jsonl")); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- e.sched.RecordAssistantTitle(e.member.ID, "claude", titledSession) }()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "is not a regular file") {
					t.Errorf("RecordAssistantTitle = %v, want a refusal of a transcript that is not a regular file", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("RecordAssistantTitle did not return within 5 s")
			}
			if b, err := os.ReadFile(target); err != nil || string(b) != "kept" {
				t.Errorf("the symlink's target holds %q (%v), want it unchanged", b, err)
			}
		})
	}
}
