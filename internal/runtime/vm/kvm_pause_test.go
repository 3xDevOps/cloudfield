//go:build kvm

package vm

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// TestKVMAPauseTheGuestRefusesLeavesTheSessionRunning boots a session VM
// whose guest then loses its cgroup tree, as one on a production host had.
// Its helper can neither freeze the session nor thaw it, and says so. The
// pause must fail with the guest's own error and leave a session that runs
// and reads as running: recorded as paused, it would refuse every exec,
// its agent's among them, with nothing able to resume it.
func TestKVMAPauseTheGuestRefusesLeavesTheSessionRunning(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wspause")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmpause-%x", time.Now().Unix())
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), domain.RunID(key)) })
	checkout, _, err := h.git.CreateRunCheckoutAt(t.Context(), ws, domain.RunID(key), base, "main", domain.DefaultBranchPrefix, "a task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	h.boot(t, key, checkout, "0:0")
	h.sh(t, key, "umount -l /sys/fs/cgroup")

	err = h.e.pause(t.Context(), key)
	if !errors.Is(err, guest.ErrNotFrozen) {
		t.Fatalf("pause of a session whose guest cannot freeze it = %v, want the guest's refusal", err)
	}
	t.Logf("the pause failed with: %v", err)
	if h.e.paused(t.Context(), key) {
		t.Error("the session reads paused after a pause its guest refused")
	}
	if code, _, _, execErr := h.e.exec(t.Context(), key, []string{"true"}, ""); execErr != nil || code != 0 {
		t.Errorf("exec after the refused pause = %d, %v", code, execErr)
	}
}
