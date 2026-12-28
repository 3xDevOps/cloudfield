package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestTheServerRestoresFilesInAVM(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	synced := 0
	p.git.syncFS = func(string) error {
		synced++
		return nil
	}
	readme := filepath.Join(p.checkout, "README")
	write := func(content string) string {
		t.Helper()
		if writeErr := os.WriteFile(readme, []byte(content), 0o644); writeErr != nil {
			t.Fatal(writeErr)
		}
		tree, stageErr := p.host.CheckoutTree(ctx, testRun)
		if stageErr != nil {
			t.Fatal(stageErr)
		}
		return tree
	}
	holds := func(want string) {
		t.Helper()
		if data, readErr := os.ReadFile(readme); readErr != nil || string(data) != want {
			t.Fatalf("README = %q, %v, want %q", data, readErr, want)
		}
	}
	then, now := write("then\n"), write("now\n")

	before, after, err := p.host.PlanRestore(ctx, testRun, now, then)
	if err != nil || before != now || after != then {
		t.Fatalf("plan = %q, %q, %v, want the two trees", before, after, err)
	}
	holds("now\n")
	if err = p.host.RestoreFiles(ctx, testRun, now, then); err != nil {
		t.Fatal(err)
	}
	holds("then\n")
	if synced != 1 {
		t.Errorf("the checkout was synced %d times, want once, for the write", synced)
	}

	write("newer\n")
	var refused *gitengine.RestoreRefused
	if err = p.host.RestoreFiles(ctx, testRun, now, then); !errors.As(err, &refused) || !strings.HasPrefix(refused.Reason, `"README" is not as it was recorded`) {
		t.Fatalf("restore over an edit = %v, want a refusal naming README", err)
	}
	holds("newer\n")
	if err = p.host.RestoreFiles(ctx, testRun, now, strings.Repeat("1", 40)); !errors.As(err, &refused) {
		t.Fatalf("restore of a lost tree = %v, want a refusal", err)
	}
	p.down.Store(true)
	if _, err = p.host.CheckoutTree(ctx, testRun); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("a tree of a stopped VM = %v, want ErrVMNotRunning", err)
	}
	if err = p.host.RestoreFiles(ctx, testRun, now, then); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("restore in a stopped VM = %v, want ErrVMNotRunning", err)
	}
}

// guestBeforeRestore answers as a guest that predates RestoreTree.
type guestBeforeRestore struct{ *gitService }

func (guestBeforeRestore) RestoreTree(context.Context, *guestpb.RestoreTreeRequest) (*guestpb.RestoreTreeReply, error) {
	return nil, status.Error(codes.Unimplemented, "method RestoreTree not implemented")
}

func TestAnOlderGuestRefusesARestore(t *testing.T) {
	p := newGitPair(t, func(s *gitService) guestpb.GitServer { return guestBeforeRestore{s} })
	tree := strings.Repeat("1", 40)
	var refused *gitengine.RestoreRefused
	if _, _, err := p.host.PlanRestore(testContext(t), testRun, tree, tree); !errors.As(err, &refused) || refused.Reason != guest.ErrGuestRestoreOutdated.Error() {
		t.Fatalf("restore on an older guest = %v, want a refusal", err)
	}
}
