package scheduler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

func (e *testEnv) makeStateDisk(t *testing.T, run domain.RunID) string {
	t.Helper()
	dir := filepath.Join(e.sched.vmDatabasesRoot(), string(run))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "disk.img"), []byte("state"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestEndingASessionKeepsItsStateDisk(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "keep my state")
	disk := e.makeStateDisk(t, run.ID)
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	waitFor(t, "the ended session's record to go", func() bool {
		_, err := os.Stat(e.sched.sidecarPath(run.ID))
		return os.IsNotExist(err)
	})
	if _, err := os.Stat(filepath.Join(disk, "disk.img")); err != nil {
		t.Fatalf("the ended session's state disk: %v", err)
	}
}

// claudeConversation writes, in home, a file for every pattern under which
// Claude Code keeps conversation id, and returns their paths.
func claudeConversation(t *testing.T, home, id string) []string {
	t.Helper()
	claude, _ := harness.Lookup("claude")
	if len(claude.ConversationFiles) == 0 {
		t.Fatal("the claude profile names no conversation files")
	}
	var paths []string
	for _, pattern := range claude.ConversationFiles {
		rel := strings.NewReplacer(harness.SessionPlaceholder, id, "*", "proj", "?", "p").Replace(pattern)
		writeHomeFile(t, home, rel, "{}")
		paths = append(paths, filepath.Join(home, filepath.FromSlash(rel)))
	}
	return paths
}

func TestDeletingASessionRemovesItsStateDiskAndItsConversationFiles(t *testing.T) {
	t.Parallel()
	const conversation, other = "0b2f6b8e-3c1d-4f5a-9e7b-1a2b3c4d5e6f", "1c9d7a3e-2b4f-4e6a-8d1c-0f9e8d7c6b5a"
	const unwound = "2d8e6b4f-1a3c-4b5d-9f7e-3c2b1a0f9e8d"
	for name, tc := range map[string]struct {
		shared   bool
		isolated domain.Permission
	}{
		"alone": {},
		// The CLI's picker opened this session's conversation in another.
		"recorded by another session": {shared: true},
		// Its agent never wrote the member's home.
		"isolated": {isolated: domain.PermissionIsolated},
	} {
		e := newTestEnv(t, nil)
		ctx := t.Context()
		home, err := e.cfg.Homes.Path(e.member.ID)
		if err != nil {
			t.Fatal(err)
		}
		r := &domain.Run{
			WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "delete me", Harness: "claude", Mode: domain.LaunchTUI,
			Status: domain.RunMerged, Branch: "cloudfield/run-delete-me", Permission: tc.isolated, CreatedAt: time.Now().Add(-time.Minute),
		}
		if err = e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		if err = e.db.SetRunAgentSession(ctx, r.ID, conversation); err != nil {
			t.Fatal(err)
		}
		if tc.shared {
			again := createStatusRun(t, e, domain.RunCompleted)
			if err = e.db.SetRunAgentSession(ctx, again.ID, conversation); err != nil {
				t.Fatal(err)
			}
		}
		disk := e.makeStateDisk(t, r.ID)
		mine, theirs := claudeConversation(t, home, conversation), claudeConversation(t, home, other)
		if !tc.shared {
			mine = append(mine, claudeConversation(t, home, unwound)...)
			if err = acphost.AppendUnwind(e.cfg.PTY.ItemLogPath(r.ID), false, acphost.Unwind{From: 1, Conversation: conversation, Previous: unwound}); err != nil {
				t.Fatal(err)
			}
		}
		if err = e.sched.DeleteRun(ctx, r.ID, e.member.ID); err != nil {
			t.Fatalf("%s: DeleteRun: %v", name, err)
		}
		if _, err = os.Stat(disk); !os.IsNotExist(err) {
			t.Errorf("%s: the deleted session's state disk: %v", name, err)
		}
		for _, p := range theirs {
			if _, err = os.Stat(p); err != nil {
				t.Errorf("%s: another conversation's %s: %v", name, p, err)
			}
		}
		kept := tc.shared || tc.isolated != ""
		for _, p := range mine {
			if _, err = os.Stat(p); os.IsNotExist(err) == kept {
				t.Errorf("%s: the session's own %s: %v", name, p, err)
			}
		}
	}
}
