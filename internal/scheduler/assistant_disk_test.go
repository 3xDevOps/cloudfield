package scheduler

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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
		"items.jsonl.bak":        16 << 10,
		"install/claude/x.js":    32 << 10,
		"instructions/CLAUDE.md": 64 << 10,
		"tools/x":                128 << 10,
		"policy/claude-code/p":   256 << 10,
	} {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	before := *e.sched.AssistantDisk(e.member.ID)
	cred, err := os.Stat(filepath.Join(dir, "home", ".claude", ".credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := before.Parts
	// One-off logs, a stray copy of the log, the sign-in record and the
	// server's own files count only in the whole directory.
	if p.Home != 1<<10+cred.Size() || p.History != 6<<10 || p.Install != 32<<10 || p.VMDatabases != 0 || p.Other < 472<<10 {
		t.Fatalf("parts %+v, want home %d, history %d, install %d, no VM disk, other at least %d", p, 1<<10+cred.Size(), 6<<10, 32<<10, 472<<10)
	}
	if before.Bytes != p.Home+p.History || before.TotalBytes != p.Home+p.History+p.Install+p.VMDatabases+p.Other {
		t.Fatalf("bytes %d total %d, want home and history, and every part", before.Bytes, before.TotalBytes)
	}

	image := filepath.Join(dir, vmDatabasesDirName, "k", "db.img")
	sparseFile(t, image, 1<<30)
	f, err := os.OpenFile(image, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt(make([]byte, 64<<10), 1<<20); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(image)
	if err != nil {
		t.Fatal(err)
	}
	held := info.Sys().(*syscall.Stat_t).Blocks * 512
	if held == 0 || held >= 1<<30 {
		t.Fatalf("the image holds %d bytes; want a written extent of a sparse disk", held)
	}
	if err = e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	after := e.sched.AssistantDisk(e.member.ID)
	if after.Parts.VMDatabases != held || after.TotalBytes-before.TotalBytes != held || after.Bytes != before.Bytes {
		t.Fatalf("VM databases %d, total grew %d, bytes %d; want %d held by the disk in the total only", after.Parts.VMDatabases, after.TotalBytes-before.TotalBytes, after.Bytes, held)
	}
}

// TestAssistantStartPassesWithOnlyOneOffLogsOverTheLimit: one-off logs,
// which neither New conversation nor Delete history deletes, count only in
// the whole directory.
func TestAssistantStartPassesWithOnlyOneOffLogsOverTheLimit(t *testing.T) {
	t.Parallel()
	e, dir := newAssistantDiskEnv(t, true)
	sparseFile(t, filepath.Join(dir, "one-offs", "w1.log"), 3<<30)
	lock := e.sched.assistantLock(e.member.ID)
	lock.Lock()
	err := e.sched.checkAssistantDisk(e.member.ID, "")
	lock.Unlock()
	if err != nil {
		t.Fatalf("a start with 3 GiB of one-off logs: %v", err)
	}
	if d := e.sched.AssistantDisk(e.member.ID); d.TotalBytes < 3<<30 || d.Bytes >= 1<<20 {
		t.Fatalf("measure %+v, want the logs in the total only", d)
	}
}

// TestAssistantLimitRefusesAtExactlyTheLimit sizes the history so the
// conversation files and history take exactly the limit, summed here
// without the measure under test.
func TestAssistantLimitRefusesAtExactlyTheLimit(t *testing.T) {
	t.Parallel()
	e, dir := newAssistantDiskEnv(t, true)
	var home int64
	err := filepath.WalkDir(filepath.Join(dir, "home"), func(_ string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || !d.Type().IsRegular() {
			return walkErr
		}
		info, err := d.Info()
		home += info.Size()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	check := func() error {
		lock := e.sched.assistantLock(e.member.ID)
		lock.Lock()
		defer lock.Unlock()
		return e.sched.checkAssistantDisk(e.member.ID, "")
	}
	log := filepath.Join(dir, "items.jsonl")
	sparseFile(t, log, 2147483648-home)
	var refusal *AssistantFilesError
	if err = check(); !errors.As(err, &refusal) {
		t.Fatalf("a start at exactly the limit = %v, want the limit's refusal", err)
	}
	if d := e.sched.AssistantDisk(e.member.ID); d.Bytes != 2147483648 || d.Parts.Home != home {
		t.Fatalf("measure %+v, want %d bytes with a home of %d", d, int64(2147483648), home)
	}
	sparseFile(t, log, 2147483647-home)
	if err = check(); err != nil {
		t.Fatalf("a start one byte below the limit: %v", err)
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

func TestDiskSharesHoldAtTheLargestSize(t *testing.T) {
	t.Parallel()
	e, _, b, measure := newMembersEnv(t)
	mine, theirs := launchedBy(t, e, e.member.ID), launchedBy(t, e, b)
	measure(mine, 1<<30)
	measure(theirs, 1<<30)
	e.sched.mu.Lock()
	e.sched.assistantDisks = map[domain.MemberID]protocol.AssistantDisk{
		e.member.ID: {TotalBytes: math.MaxInt64},
		b:           {TotalBytes: 1},
	}
	shares := e.sched.diskSharesLocked()
	e.sched.mu.Unlock()
	if shares.use[e.member.ID] != math.MaxInt64 || shares.rank[mine] != math.MaxInt64 || shares.rank[theirs] != -1 {
		t.Fatalf("use %v rank %v; want the largest use held at its maximum and ranked first", shares.use, shares.rank)
	}
}

// TestAPartialAssistantMeasureKeepsItsMemberRanked: a walk past the caps
// keeps the whole directory at least at its last measure, and its member
// is never left alone as below the average, here 20.5 GiB.
func TestAPartialAssistantMeasureKeepsItsMemberRanked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, _, b, measure := newMembersEnv(t, func(c *Config) { c.AssistantDir, c.AssistantSandbox = dir, true })
	mine, theirs := launchedBy(t, e, e.member.ID), launchedBy(t, e, b)
	measure(mine, 1<<30)
	measure(theirs, 30<<30)
	member := filepath.Join(dir, string(e.member.ID))
	sparseFile(t, filepath.Join(member, "install", "claude", "big"), 10<<30)
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(member, "home", strings.Repeat("d/", disk.SessionDepth+2))
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(member, "install", "claude", "big"), filepath.Join(deep, "big")); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	d := e.sched.AssistantDisk(e.member.ID)
	e.sched.mu.Lock()
	shares := e.sched.diskSharesLocked()
	e.sched.mu.Unlock()
	if !d.Uncounted || d.TotalBytes < 10<<30 || shares.rank[mine] < 0 {
		t.Fatalf("measure %+v, rank %v; want the partial measure kept at its last size and its member's session not left alone", d, shares.rank)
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
