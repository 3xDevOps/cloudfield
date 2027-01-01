package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func TestBackupRestoreConversation(t *testing.T) {
	ctx := t.Context()
	src := t.TempDir()
	id, err := serverID(src)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(server.StorePath(src))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	w := &domain.Workspace{Name: "project"}
	m := &domain.Member{DisplayName: "Developer", PublicKey: deviceKey(t), Role: domain.RoleCollaborator, Color: "#e6194b"}
	if err = db.CreateWorkspace(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateMember(ctx, m); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{MemberID: m.ID, WorkspaceID: w.ID, Status: domain.RunRunning,
		Mode: domain.LaunchTUI, Harness: "claude", Task: "check build", Branch: "feature", Worktree: filepath.Join(src, "checkouts", "old")}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = db.SetRunAgentSession(ctx, run.ID, "conversation-1"); err != nil {
		t.Fatal(err)
	}
	r := string(run.ID)
	transcript := filepath.Join("transcripts", r+".items.jsonl")
	log, err := acphost.OpenLog(filepath.Join(src, transcript))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	if err = log.Append(&acphost.Item{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "user", Text: "check build"}}); err != nil {
		t.Fatal(err)
	}
	objects, err := artifact.OpenLocal(src)
	if err != nil {
		t.Fatal(err)
	}
	block := []byte("session disk block")
	digest := sha256.Sum256(block)
	if err = objects.Put(ctx, digest, block); err != nil {
		t.Fatal(err)
	}
	kept := []string{"scheduler/vm-databases/" + r + "/disk.img",
		"checkouts/" + r + ".diffsnap/summary", "repos/project.git/HEAD", "homes/member/package.lock", "artifacts/park",
		"vm/images/bases/local-test/base", "vm/images/tags.json", "homes/member/.config/file",
		"logins/member/agent/login", "trigger-keys/ws.json", "preference-tombstones", "controller-epoch"}
	skipped := []string{"checkouts/" + r + "/live", "scratch/cache", "repos/project.git/packed-refs.lock", "repos/project.git/refs/heads/main.lock",
		"vm/images/bases/other/base", "vm/" + r + "/memory", "operator.last.json"}
	for _, name := range append(kept, skipped...) {
		path := filepath.Join(src, name)
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte("8\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, pipe := range []string{"homes/member/pipe", "logins/member/agent/pipe", "transcripts/pipe"} {
		if err = unix.Mkfifo(filepath.Join(src, pipe), 0600); err != nil {
			t.Fatal(err)
		}
		skipped = append(skipped, pipe)
	}
	sidecar := filepath.Join("scheduler", r+".json")
	if err = os.WriteFile(filepath.Join(src, sidecar), []byte(`{"person_paused":true,"container_id":"old","run_id":"`+r+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	historyDir := filepath.Join("checkouts", r+".diffsnap")
	alternates := filepath.Join(historyDir, "objects", "info", "alternates")
	if err = os.MkdirAll(filepath.Dir(filepath.Join(src, alternates)), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(src, alternates), []byte(filepath.Join(src, historyDir, "checked-objects", "objects")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "backup.tar")
	if err = recoveryCommand("backup", []string{"--snapshot", src, "--output", archive}, io.Discard); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("writable input: %v", err)
	}
	// No writes during this cut, but the latest conversation is still in the WAL.
	sum, err := archiveSnapshot(src, archive)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetRunAgentSession(ctx, run.ID, "later"); err != nil {
		t.Fatal(err)
	}
	if _, err = archiveSnapshot(src, archive); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second backup: %v", err)
	}
	dst := filepath.Join(t.TempDir(), "restored")
	if _, err = restoreSnapshot(archive, strings.Repeat("0", 64), dst, 0); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("wrong digest: %v", err)
	}
	if _, err = restoreSnapshot(archive, sum, dst, ^uint64(0)); err == nil || !strings.Contains(err.Error(), "exhausted") {
		t.Fatalf("epoch overflow: %v", err)
	}
	if _, err = os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial restore visible: %v", err)
	}
	var result bytes.Buffer
	args := []string{"--input", archive, "--data-dir", dst, "--sha256", sum, "--epoch-floor", "11"}
	if err = recoveryCommand("restore", args, &result); err == nil {
		t.Fatal("accepted restore with no fencing decision")
	}
	if err = recoveryCommand("restore", append(args, "--drill"), &result); err != nil || result.String() != "12\n" {
		t.Fatalf("restore: %q, %v", result.String(), err)
	}
	restored, err := artifact.OpenLocal(dst)
	if err != nil {
		t.Fatal(err)
	}
	if got, getErr := restored.Get(ctx, digest); getErr != nil || !bytes.Equal(got, block) {
		t.Fatalf("read restored session block: %v", getErr)
	}
	if epoch, epochErr := store.ControllerEpoch(dst); epochErr != nil || epoch != 12 {
		t.Fatalf("restored epoch %d, %v", epoch, epochErr)
	}
	if got, idErr := serverID(dst); idErr != nil || got != id {
		t.Fatalf("server identity changed: %v", idErr)
	}
	for name, want := range map[string]string{sidecar: `"person_paused":true`, alternates: "../checked-objects/objects\n"} {
		data, readErr := os.ReadFile(filepath.Join(dst, name))
		if readErr != nil || !strings.Contains(string(data), want) || bytes.Contains(data, []byte("container_id")) || bytes.Contains(data, []byte(src)) {
			t.Errorf("%s: %q, %v", name, data, readErr)
		}
	}
	for _, name := range kept {
		if _, err = os.Stat(filepath.Join(dst, name)); err != nil {
			t.Error(err)
		}
	}
	for _, name := range skipped {
		if _, err = os.Stat(filepath.Join(dst, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected %s: %v", name, err)
		}
	}
	if _, err = restoreSnapshot(archive, sum, dst, 0); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing destination: %v", err)
	}
	history, err := acphost.OpenLogReadOnly(filepath.Join(dst, transcript))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = history.Close() }()
	items, err := history.ReadAfter(0, 10)
	if err != nil || len(items) != 1 || items[0].Message == nil || items[0].Message.Text != "check build" {
		t.Fatalf("restored transcript = %v, %v", items, err)
	}
	copyDB, err := store.Open(server.StorePath(dst))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = copyDB.Close() }()
	got, err := copyDB.GetRun(ctx, run.ID)
	if err != nil || got.HarnessSessionID != "conversation-1" || got.SandboxReleasedAt == nil || got.Worktree != "" || got.Status != domain.RunNeedsAttention {
		t.Fatalf("restored session = %+v, %v", got, err)
	}
	if err = copyDB.ClaimRunSandbox(ctx, got); err != nil {
		t.Fatal(err)
	}
	// A kept checkout can retain an earlier refusal instead of checkout-kept.
	for _, outcome := range []domain.PublishOutcome{
		domain.PublishCheckoutKept, domain.PublishRefused, domain.PublishBranchMoved,
		domain.PublishBranchDeleted, domain.PublishCommitFailed, domain.PublishFailed,
	} {
		if err = db.SetPublishRefusal(ctx, domain.PublishRefusal{Run: run.ID, Key: run.ID, Workspace: w.ID, Outcome: outcome, Bound: 1024, UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if _, err = archiveSnapshot(src, archive+".kept"); err == nil || !strings.Contains(err.Error(), "park") {
			t.Fatalf("unparked %s: %v", outcome, err)
		}
	}
}

func TestBackupNeedsParkedCheckout(t *testing.T) {
	dir := t.TempDir()
	held := filepath.Join(dir, "checkouts", "run-one.diffsnap")
	if err := os.MkdirAll(held, 0700); err != nil {
		t.Fatal(err)
	}
	for _, mark := range []string{"uncarried", "commit-refused", "copy-refused"} {
		if err := os.WriteFile(filepath.Join(held, mark), []byte("stash"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := snapshotFiles(dir, t.TempDir(), io.Discard); err == nil || !strings.Contains(err.Error(), "park") {
			t.Fatalf("kept checkout: %v", err)
		}
		if err := os.Remove(filepath.Join(held, mark)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupOptIn(t *testing.T) {
	for _, enabled := range []string{"", "1"} {
		t.Setenv("CLOUDFIELD_BACKUP", enabled)
		var out bytes.Buffer
		usage(&out)
		for _, command := range []string{"backup", "restore"} {
			if strings.Contains(out.String(), "\n  "+command+" ") != (enabled == "1") {
				t.Fatalf("unexpected %s visibility with CLOUDFIELD_BACKUP=%q", command, enabled)
			}
		}
	}
}

func TestVMLiveAlternate(t *testing.T) {
	d, overlay := t.TempDir(), t.TempDir()
	file := "checkouts/run-live.diffsnap/objects/info/alternates"
	if err := os.MkdirAll(filepath.Dir(filepath.Join(d, file)), 0700); err != nil {
		t.Fatal(err)
	}
	const relative = "../../../repos/ws-demo.git/objects\n"
	for _, path := range []string{"/old/repos/ws-demo.git/objects\n", relative, "/old/repos/ws-demo.git/objects\n/outside\n", "../../../../repos/ws-demo.git/objects\n"} {
		if err := os.WriteFile(filepath.Join(d, file), []byte(path), 0600); err != nil {
			t.Fatal(err)
		}
		err := snapshotFiles(d, overlay, io.Discard)
		if strings.Contains(path, "outside") || strings.HasPrefix(path, "../../../../") {
			if err == nil {
				t.Fatalf("accepted alternate %q", path)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		p, err := os.ReadFile(filepath.Join(overlay, file))
		if err != nil || string(p) != relative {
			t.Fatalf("expected portable workspace alternate, got %q, %v", p, err)
		}
	}
}

func TestBackupRejectsLinkedDatabaseFiles(t *testing.T) {
	for _, name := range []string{"cloudfield.db", "cloudfield.db-wal"} {
		dir := t.TempDir()
		if err := os.Symlink("elsewhere", filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		if err := snapshotFiles(dir, t.TempDir(), io.Discard); err == nil || !strings.Contains(err.Error(), name+": snapshot root is a symlink") {
			t.Errorf("snapshot with linked %s: %v", name, err)
		}
		if _, err := checkRecoveryFiles(dir); err == nil || !strings.Contains(err.Error(), "expected a regular database file: "+name) {
			t.Errorf("restore with linked %s: %v", name, err)
		}
	}
}

func TestBackupServerFiles(t *testing.T) {
	dir := t.TempDir()
	if err := unix.Mkfifo(filepath.Join(dir, "controller-epoch"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := snapshotFiles(dir, t.TempDir(), io.Discard); err == nil || !strings.Contains(err.Error(), "unsupported file") {
		t.Fatalf("unexpected epoch file: %v", err)
	}
}

func TestRestoreSavedRepositoriesWithoutTheSource(t *testing.T) {
	src := t.TempDir()
	if _, err := serverID(src); err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(server.StorePath(src))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	git := func(dir, input string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(input)
		out, gitErr := cmd.CombinedOutput()
		if gitErr != nil {
			t.Fatalf("git %v: %v: %s", args, gitErr, out)
		}
		return strings.TrimSpace(string(out))
	}
	repo := filepath.Join("repos", "ws-demo.git")
	git(src, "", "init", "--quiet", "--bare", repo)
	base := git(filepath.Join(src, repo), "workspace", "hash-object", "-w", "--stdin")
	private := map[string]string{}
	for _, session := range []string{"run-one.git", "run-two.git"} {
		saved := filepath.Join(repo, "saved", session)
		git(src, "", "init", "--quiet", "--bare", saved)
		objects := filepath.Join(src, repo, "objects")
		if session == "run-two.git" {
			objects = "../../../objects"
		}
		if err = os.WriteFile(filepath.Join(src, saved, "objects", "info", "alternates"), []byte(objects+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		private[session] = git(filepath.Join(src, saved), session, "hash-object", "-w", "--stdin")
	}
	archive := filepath.Join(t.TempDir(), "saved.tar")
	digest, err := archiveSnapshot(src, archive)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(src, filepath.Join(t.TempDir(), "offline")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "restored")
	if _, err = restoreSnapshot(archive, digest, dst, 0); err != nil {
		t.Fatal(err)
	}
	for session, blob := range private {
		saved := filepath.Join(dst, repo, "saved", session)
		for id, want := range map[string]string{base: "workspace", blob: session} {
			if got := git(saved, "", "cat-file", "blob", id); got != want {
				t.Fatalf("%s: read %q, want %q", session, got, want)
			}
		}
	}
}

func TestRestoreRequiresOneObjectDirectoryOfTheSameWorkspace(t *testing.T) {
	stage := t.TempDir()
	name := filepath.Join(stage, "repos", "ws-a.git", "saved", "run-one.git", "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{
		"/old/repos/ws-b.git/objects\n",
		"/old/repos/ws-b.git/objects\n/old/repos/ws-a.git/objects\n",
		"../../../../ws-b.git/objects\n",
	} {
		if err := os.WriteFile(name, []byte(other), 0600); err != nil {
			t.Fatal(err)
		}
		if err := relocateSavedRepositories(stage); err == nil || !strings.Contains(err.Error(), "unexpected workspace link") {
			t.Fatalf("alternate %q: %v", other, err)
		}
	}
}
