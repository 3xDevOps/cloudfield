package scheduler

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// A session's VM state disk is one for its carried starts and another for
// its ordinary starts; neither start mounts the other's. An ordinary start
// mounts the disk it always has.
func TestCarriedAndOrdinaryStartsMountTheirOwnStateDisk(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ada := &domain.Member{DisplayName: "Ada", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleSuperAdmin}
	if err = db.CreateMember(ctx, ada); err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir(), Runtime: vmRuntime{}},
		runs: map[domain.RunID]*supervised{}}
	ws := &domain.Workspace{ID: "ws"}
	for _, agent := range []string{"omp", "antigravity"} {
		t.Run(agent, func(t *testing.T) {
			profile, ok := harness.Lookup(agent)
			if !ok {
				t.Fatalf("no %s profile", agent)
			}
			run := &domain.Run{ID: domain.RunID("run-" + agent), MemberID: ada.ID, Harness: agent, Permission: domain.PermissionDefault}
			disks := map[bool]string{
				false: filepath.Join(s.vmDatabasesRoot(), string(run.ID)),
				true:  filepath.Join(s.vmDatabasesRoot(), string(run.ID)+carriedScratchSuffix),
			}
			for _, confined := range []bool{true, false, true} {
				s.mu.Lock()
				s.runs[run.ID] = &supervised{runID: run.ID, confined: carry.Confinement{Confined: confined}}
				s.mu.Unlock()
				plan, err := s.BuildEnvironmentPlan(ctx, run, ws, ada, profile, EnvironmentPurposeRun)
				if err != nil {
					t.Fatalf("confined %v: %v", confined, err)
				}
				state := 0
				for _, m := range plan.Mounts {
					if m.Kind != runtime.MountState && m.Kind != runtime.MountSeed {
						continue
					}
					state++
					if m.HostPath != disks[confined] {
						t.Errorf("confined %v: %s mounts state disk %s, want %s", confined, m.ContainerPath, m.HostPath, disks[confined])
					}
				}
				if state < len(profile.VMState) {
					t.Errorf("confined %v: %d state mounts, want at least %d", confined, state, len(profile.VMState))
				}
				if _, err = os.Stat(disks[confined]); err != nil {
					t.Errorf("confined %v: the start's disk directory: %v", confined, err)
				}
			}
		})
	}
}

// The carried state disk goes with the carried directory when the sandbox
// is gone, while the ordinary one stays until the session is deleted;
// deleting the session removes both.
func TestTheCarriedStateDiskGoesWithTheCarriedDirectory(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	const run = "run-both"
	ordinary, carried := e.makeStateDisk(t, run), e.makeStateDisk(t, run+carriedScratchSuffix)
	e.sched.removeSandboxFiles(run)
	if _, err := os.Stat(carried); !os.IsNotExist(err) {
		t.Errorf("carried state disk after the sandbox went: %v, want gone", err)
	}
	if _, err := os.Stat(ordinary); err != nil {
		t.Errorf("ordinary state disk after the sandbox went: %v, want kept", err)
	}
	e.makeStateDisk(t, run+carriedScratchSuffix)
	if err := e.sched.removeVMDatabases(run); err != nil {
		t.Fatal(err)
	}
	for _, disk := range []string{ordinary, carried} {
		if _, err := os.Stat(disk); !os.IsNotExist(err) {
			t.Errorf("state disk %s after the session's deletion: %v, want gone", disk, err)
		}
	}
}

// The scratch sweep removes a carried state disk whose session's row is
// gone and keeps one whose row exists.
func TestTheScratchSweepRemovesAnOrphanCarriedStateDisk(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ended := createStatusRun(t, e, domain.RunMerged)
	old := time.Now().Add(-2 * scratchOrphanAge)
	kept := e.makeStateDisk(t, ended.ID+carriedScratchSuffix)
	gone := e.makeStateDisk(t, "run-gone"+carriedScratchSuffix)
	for _, disk := range []string{kept, gone} {
		if err := os.Chtimes(disk, old, old); err != nil {
			t.Fatal(err)
		}
	}
	e.sched.sweepScratch(t.Context())
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("carried state disk whose row exists: %v, want kept", err)
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("carried state disk whose row is gone: %v, want removed", err)
	}
}
