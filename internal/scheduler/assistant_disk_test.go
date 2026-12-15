package scheduler

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// newAssistantDiskEnv is a server with the assistant-sandbox option set to
// sandbox and a member whose Assistant is signed in to Claude Code.
func newAssistantDiskEnv(t *testing.T, sandbox bool) (*testEnv, string) {
	t.Helper()
	assistantDir := filepath.Join(t.TempDir(), "assistant")
	e := newTestEnv(t, func(c *Config) {
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = assistantDir
		c.AssistantSandbox = sandbox
		c.AssistantEgress = &fakeAssistantEgress{}
		_, c.AssistantIssuer = newFakeIssuer(t)
	})
	withCoordination(t, e)
	if err := e.sched.markAssistantSignIn(e.member.ID, "claude"); err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, AssistantHomeDir(assistantDir, e.member.ID), ".claude/.credentials.json",
		`{"claudeAiOauth":{"accessToken":"a","refreshToken":"alice~0","scopes":["user:inference"],"subscriptionType":"max"}}`)
	return e, filepath.Join(assistantDir, string(e.member.ID))
}

// sparseFile makes path a file of size bytes that holds none of them.
func sparseFile(t *testing.T, path string, size int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err = f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}

func TestAssistantDirectoryPartsFollowTheLayout(t *testing.T) {
	t.Parallel()
	e, dir := newAssistantDiskEnv(t, true)
	for rel, size := range map[string]int64{
		"home/.claude/projects/-assistant/s.jsonl": 1 << 10,
		"items.jsonl":            2 << 10,
		"history/3.jsonl":        4 << 10,
		"one-offs/w1.log":        8 << 10,
		"install/claude/x.js":    16 << 10,
		"instructions/CLAUDE.md": 32 << 10,
		"tools/x":                64 << 10,
		"policy/claude-code/p":   128 << 10,
	} {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sparseFile(t, filepath.Join(dir, vmDatabasesDirName, "k", "db.img"), 1<<30)
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	d := e.sched.AssistantDisk(e.member.ID)
	cred, err := os.Stat(filepath.Join(dir, "home", ".claude", ".credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := d.Parts
	// The start's sign-in record and the server's own files are other too.
	if p.Home != 1<<10+cred.Size() || p.History != 14<<10 || p.Install != 16<<10 || p.Other < 224<<10 {
		t.Fatalf("parts %+v, want home %d, history %d, install %d, other at least %d", p, 1<<10+cred.Size(), 14<<10, 16<<10, 224<<10)
	}
	if d.Parts.VMDatabases >= 1<<20 {
		t.Fatalf("the VM database disk counts %d, want what it holds, not its 1 GiB size", d.Parts.VMDatabases)
	}
	if d.Bytes != p.Home+p.History || d.TotalBytes != p.Home+p.History+p.Install+p.VMDatabases+p.Other {
		t.Fatalf("bytes %d total %d, want home and history, and every part", d.Bytes, d.TotalBytes)
	}
}

func TestNewConversationMeasuresTheAssistantDirectory(t *testing.T) {
	t.Parallel()
	e, dir := newAssistantDiskEnv(t, true)
	sparseFile(t, filepath.Join(dir, "home", ".claude", "projects", "-assistant", "s.jsonl"), 2<<30)
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.DiscardAssistantState(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	if d := e.sched.AssistantDisk(e.member.ID); d == nil || d.Parts.Home >= 1<<20 || d.TotalBytes >= 1<<30 {
		t.Fatalf("measure after New conversation %+v, want the deleted conversation files gone from it", d)
	}
}

func TestAssistantDirectoryCountsInTheMembersDiskUse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, _, b, measure := newMembersEnv(t, func(c *Config) { c.AssistantDir, c.AssistantSandbox = dir, true })
	mine, theirs := launchedBy(t, e, e.member.ID), launchedBy(t, e, b)
	measure(mine, 1<<30)
	measure(theirs, 5<<30)
	sparseFile(t, filepath.Join(dir, string(e.member.ID), "install", "claude", "big"), 10<<30)
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	shares := e.sched.diskSharesLocked()
	e.sched.mu.Unlock()
	if mineUse := shares.use[e.member.ID]; mineUse < 11<<30 || shares.rank[mine] != mineUse || shares.rank[theirs] != -1 {
		t.Fatalf("use %v rank %v; want the member with the large Assistant directory above the one with the larger sandbox", shares.use, shares.rank)
	}
}

func TestDiskReclaimKeepsTheAssistantDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, _, b, measure := newMembersEnv(t, func(c *Config) { c.AssistantDir, c.AssistantSandbox = dir, true })
	var files []string
	for _, rel := range []string{"home/.claude/projects/-assistant/s.jsonl", "items.jsonl", "history/1.jsonl", "one-offs/w.log", "install/claude/x.js", "instructions/CLAUDE.md", "tools/x", "policy/claude-code/p", vmDatabasesDirName + "/k/db.img"} {
		path := filepath.Join(dir, string(e.member.ID), rel)
		sparseFile(t, path, 1<<20)
		files = append(files, path)
	}
	old := time.Now().Add(-90 * 24 * time.Hour)
	for _, path := range files {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	other := asleepBy(t, e, b)
	mine := e.asleepACP(t)
	measure(other, 3<<30)
	measure(mine, 3<<30)
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	e.sched.reclaimMu.Lock()
	ended := !e.sched.reclaimSpent.at.IsZero()
	e.sched.reclaimMu.Unlock()
	if !ended {
		t.Fatal("the pass ended before its last step")
	}
	for _, path := range files {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("disk reclaim removed %s: %v", path, err)
		}
	}
}
