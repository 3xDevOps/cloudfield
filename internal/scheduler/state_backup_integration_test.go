//go:build integration

package scheduler

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Use a synthetic conversation database in each profile's numbered
// directory. This exercises backup and restore without agent logins.
func TestIntegrationStateDisksInAStoppedServerBackup(t *testing.T) {
	for _, tool := range []string{"mkfs.ext4", "debugfs"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("needs %s", tool)
		}
	}
	ctx := t.Context()
	data := t.TempDir()
	db, err := store.OpenDurable(filepath.Join(data, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	objects, err := artifact.OpenLocal(data)
	if err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Member", PublicKey: testPublicKey(t), Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	var runs []*domain.Run
	for _, profile := range harness.Profiles() {
		if len(profile.VMState) == 0 {
			continue
		}
		r := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "test conversation", Harness: profile.Name,
			HarnessSessionID: "conversation-" + profile.Name, Mode: domain.LaunchTUI, Status: domain.RunRunning}
		if err = db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r)
		writeConversationPoint(t, db, objects, r, profile)
	}
	if len(runs) == 0 {
		t.Fatal("no profiles with state disks")
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	backup := t.TempDir()
	if err = os.CopyFS(backup, os.DirFS(data)); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(data); err != nil {
		t.Fatal(err)
	}
	restored, err := store.OpenDurable(filepath.Join(backup, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	objects, err = artifact.OpenLocal(backup)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		t.Run(r.Harness, func(t *testing.T) {
			got, readErr := restored.GetRun(ctx, r.ID)
			if readErr != nil || got.Harness != r.Harness || got.HarnessSessionID != r.HarnessSessionID {
				t.Fatalf("restore session %s: %v", r.ID, readErr)
			}
			s := &Scheduler{cfg: Config{StateDir: t.TempDir(), StatePoints: restored, StateObjects: objects}}
			if readErr = s.restoreMissingState(ctx, got); readErr != nil {
				t.Fatal(readErr)
			}
			dir := filepath.Join(s.vmDatabasesRoot(), string(got.ID))
			profile, _ := harness.Lookup(got.Harness)
			checkConversations(t, dir, got.HarnessSessionID, profile)
		})
	}
}

func writeConversationPoint(t *testing.T, db *store.DB, objects *artifact.Folder, r *domain.Run, profile harness.Profile) {
	t.Helper()
	root := t.TempDir()
	var dirs []string
	for i, state := range profile.VMState {
		dirs = append(dirs, state.Dir)
		sub := filepath.Join(root, strconv.Itoa(i))
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		agent, err := sql.Open("sqlite", filepath.Join(sub, "conversation.db"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = agent.ExecContext(t.Context(), "CREATE TABLE messages (session TEXT, body TEXT)")
		if err == nil {
			_, err = agent.ExecContext(t.Context(), "INSERT INTO messages VALUES (?, ?)", r.HarnessSessionID, state.Dir)
		}
		if err = errors.Join(err, agent.Close()); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "state.img")
	if out, err := exec.CommandContext(t.Context(), "mkfs.ext4", "-q", "-F", "-d", root, path, "16M").CombinedOutput(); err != nil {
		t.Fatalf("make disk: %v: %s", err, out)
	}
	disk, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	c := artifact.Capture{Run: r.ID, Generation: r.VMGeneration, Wake: 1, At: time.Now(), Clean: true}
	if _, err = db.CaptureState(t.Context(), objects, c, dirs, disk); err != nil {
		t.Fatal(err)
	}
}

func checkConversations(t *testing.T, dir, session string, profile harness.Profile) {
	t.Helper()
	dirs, err := readStateDirs(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range profile.VMState {
		i := slices.Index(dirs, state.Dir)
		if i < 0 {
			t.Fatalf("missing %s in %v", state.Dir, dirs)
		}
		cmd := exec.CommandContext(t.Context(), "debugfs", "-R", fmt.Sprintf("dump /%d/conversation.db restored.db", i), filepath.Join(dir, "disk.img"))
		cmd.Dir = t.TempDir()
		if out, dumpErr := cmd.CombinedOutput(); dumpErr != nil {
			t.Fatalf("extract database: %v: %s", dumpErr, out)
		}
		agent, openErr := sql.Open("sqlite", "file:"+filepath.Join(cmd.Dir, "restored.db")+"?mode=ro")
		if openErr != nil {
			t.Fatal(openErr)
		}
		var got string
		err = agent.QueryRowContext(t.Context(), "SELECT body FROM messages WHERE session = ?", session).Scan(&got)
		if err = errors.Join(err, agent.Close()); err != nil || got != state.Dir {
			t.Fatalf("conversation in %s: got %q, %v", state.Dir, got, err)
		}
	}
}
