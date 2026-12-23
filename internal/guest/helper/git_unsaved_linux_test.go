package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// The server proves the work of a checkout in a VM through the guest's git
// service, which lists what the guest alone can see and leaves it be.
func TestAVMCheckoutIsProvenSavedThroughItsGuest(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	run := &domain.Run{ID: testRun, WorkspaceID: testWorkspace}
	parent := &domain.Run{ID: "lead", WorkspaceID: testWorkspace, Branch: "main"}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(p.checkout, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	unsaved := func(want string) {
		t.Helper()
		var work *gitengine.UnsavedError
		if saved, err := p.host.ProveSaved(ctx, run, parent); !errors.As(err, &work) || !strings.Contains(work.Reason, want) {
			t.Fatalf("ProveSaved = %+v, %v; want unsaved work naming %q", saved, err, want)
		}
	}
	saved := func() {
		t.Helper()
		head := runGit(t, p.checkout, "rev-parse", "HEAD")
		got, err := p.host.ProveSaved(ctx, run, parent)
		if err != nil || len(got) != 1 || got[0].Commit != head {
			t.Fatalf("ProveSaved = %+v, %v; want the checkout at %s", got, err, head)
		}
	}
	saved()
	write("notes.txt", "notes")
	unsaved("not committed")
	write(".gitignore", ".env\n")
	runGit(t, p.checkout, "add", "-A")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "notes")
	unsaved("on neither branch")
	if _, err := p.host.PublishRunBranch(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	saved()
	write(".env", "NOTE=1")
	got, err := p.host.ProveSaved(ctx, run, parent)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Ignored, []string{".env"}) {
		t.Fatalf("ProveSaved = %+v, %v; want the ignored file named", got, err)
	}
	if status := runGit(t, p.checkout, "status", "--porcelain"); status != "" {
		t.Fatalf("the proof left %q in the checkout", status)
	}
}

// checkoutDisk is where a VM mounts the disk of p's checkout.
func (p *gitPair) checkoutDisk(t *testing.T) string {
	t.Helper()
	disk := filepath.Join(p.git.disks, string(testRun))
	if err := os.MkdirAll(disk, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.checkout, filepath.Join(disk, gitengine.PreparedDir)); err != nil {
		t.Fatal(err)
	}
	return disk
}

// The boot of a VM on a kept checkout disk moves the ignored files out of
// the session's reach, a boot after a stopped one finds them, and the end of
// the setup script brings them back.
func TestAVMsSetupScriptDoesNotReachKeptIgnoredFiles(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	disk := p.checkoutDisk(t)
	env := filepath.Join(p.checkout, ".env")
	if err := os.WriteFile(env, []byte("by hand"), 0o600); err != nil {
		t.Fatal(err)
	}
	boot := &guestpb.Checkout{
		Key: string(testRun), Workspace: string(testWorkspace), Branch: p.branch, Base: p.base, BaseBranch: "main",
		Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid()), Ignored: []string{".env", "node_modules/"},
	}
	for range 2 {
		if _, err := p.git.setup(ctx, []*guestpb.Checkout{boot}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(env); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the setup script sees the kept file: %v", err)
		}
		if err := os.WriteFile(env, []byte("fresh"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if moved, err := returnIgnoredTo(ctx, disk, p.checkout); err != nil || len(moved) != 0 {
		t.Fatalf("returnIgnoredTo = %q, %v", moved, err)
	}
	if got, err := os.ReadFile(env); err != nil || string(got) != "by hand" {
		t.Fatalf("the kept file reads %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(disk, ignoredAside)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the folder it was in is still there: %v", err)
	}
}

// guestBeforeIgnored is a helper from before Checkout.ignored.
type guestBeforeIgnored struct{ *gitService }

func (g guestBeforeIgnored) Setup(ctx context.Context, req *guestpb.SetupRequest) (*guestpb.SetupReply, error) {
	reply, err := g.gitService.Setup(ctx, req)
	if reply != nil {
		reply.IgnoredAside = false
	}
	return reply, err
}

func TestAHelperThatCannotKeepIgnoredFilesFromSetupStartsNothing(t *testing.T) {
	p := newGitPair(t, nil)
	p.checkoutDisk(t)
	p.stop()
	p.socket = filepath.Join(t.TempDir(), "old.sock")
	p.serve(t, func(s *gitService) guestpb.GitServer { return guestBeforeIgnored{s} }, nil)
	client, err := guest.DialGit(p.socket)
	if err != nil {
		t.Fatal(err)
	}
	boot := guest.Checkout{Key: string(testRun), Workspace: string(testWorkspace), Branch: p.branch, Base: p.base, BaseBranch: "main", UID: os.Getuid(), GID: os.Getgid()}
	if _, err = client.Setup(testContext(t), []guest.Checkout{boot}); err != nil {
		t.Fatalf("a boot with nothing to keep = %v", err)
	}
	boot.Ignored = ".env"
	if _, err = client.Setup(testContext(t), []guest.Checkout{boot}); err == nil || !strings.Contains(err.Error(), "older than the Cloudfield server") {
		t.Fatalf("a boot that must keep a file from setup = %v", err)
	}
}
