//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestKVMAHaltedSpareIsRemovedWithoutItsGuest leaves a spare halted in a
// real VM and removes it, then does so again with every process of the
// VM's unit stopped, so that neither the guest nor Cloud Hypervisor
// answers. Nothing of a spare is kept, so neither removal may wait on the
// guest: both are timed, and must be done in seconds.
func TestKVMAHaltedSpareIsRemovedWithoutItsGuest(t *testing.T) {
	for _, silent := range []bool{false, true} {
		name := "halted"
		if silent {
			name = "halted with its monitor stopped"
		}
		t.Run(name, func(t *testing.T) {
			e, _, _ := kvmEnhancedSession(t, func(cfg *Config) {
				cfg.Store = storetest.Unscoped{DB: cfg.Store.(storetest.Unscoped).WithSpares()}
			})
			spare := e.waitSpare(t)
			sc, err := e.sched.readSidecar(spare)
			if err != nil {
				t.Fatal(err)
			}
			cid := runtime.ID(sc.ContainerID)
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				e.sched.DropSpares(ctx, e.member.ID, true)
				_ = e.cfg.Runtime.Destroy(ctx, cid)
			})
			if !e.cfg.Runtime.(runtime.HaltRuntime).Halted(t.Context(), cid) {
				t.Fatal("the waiting spare's VM is not halted")
			}
			if silent {
				if out, killErr := exec.Command("systemctl", "kill", "--signal=SIGSTOP", "cloudfield-"+string(cid)+".service").CombinedOutput(); killErr != nil {
					t.Fatalf("stop the processes of the spare's unit: %v: %s", killErr, out)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			began := time.Now()
			e.sched.DropSpares(ctx, e.member.ID, true)
			spares, listErr := e.sched.cfg.Store.ListSpareRuns(t.Context())
			_, vmErr := e.cfg.Runtime.Inspect(t.Context(), cid)
			took := time.Since(began)
			if listErr != nil || len(spares) != 0 || !errors.Is(vmErr, runtime.ErrNotFound) {
				t.Fatalf("%s after its removal began the spare is still there: %d spare sessions (%v), its VM: %v", took.Round(time.Millisecond), len(spares), listErr, vmErr)
			}
			t.Logf("the spare was gone with its VM %s after its removal began", took.Round(time.Millisecond))
			if took > 5*time.Second {
				t.Errorf("removing the spare took %s: it waited on its guest", took.Round(time.Millisecond))
			}
		})
	}
}
