package scheduler

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/ompbroker"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// A confined session VM at Default, with the omp broker on, mounts nothing
// writable from the member home beside its overlay but the agent's own
// login files: no omp plugins, sessions or blobs, and no account config.
func TestConfinedVMDoesNotShareOMPPlugins(t *testing.T) {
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
	// A unix socket's path must stay short, unlike t.TempDir's.
	state, err := os.MkdirTemp("", "omp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: state, Runtime: vmRuntime{}}, runs: map[domain.RunID]*supervised{}}
	s.useOMPBroker(ompbroker.NewManager(ompbroker.Config{Dir: t.TempDir()}))
	homePath, err := homes.Path(ada.ID)
	if err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{ID: "ws"}
	for _, agent := range []string{"claude", "omp"} {
		t.Run(agent, func(t *testing.T) {
			profile, ok := harness.Lookup(agent)
			if !ok {
				t.Fatalf("no %s profile", agent)
			}
			logins, err := profile.LoginPaths()
			if err != nil {
				t.Fatal(err)
			}
			for _, confined := range []bool{false, true} {
				run := &domain.Run{ID: domain.RunID("run-" + agent), MemberID: ada.ID, Harness: agent, Permission: domain.PermissionDefault}
				s.mu.Lock()
				s.runs[run.ID] = &supervised{runID: run.ID, confined: carry.Confinement{Confined: confined}}
				s.mu.Unlock()
				plan, err := s.BuildEnvironmentPlan(ctx, run, ws, ada, profile, EnvironmentPurposeRun)
				if err != nil {
					t.Fatalf("confined %v: %v", confined, err)
				}
				var shared []string
				for _, m := range plan.Mounts[1:] {
					if m.HostPath == homePath && !m.ReadOnly && !slices.Contains(logins, m.Subpath) {
						shared = append(shared, m.Subpath)
					}
				}
				switch {
				case confined && len(shared) > 0:
					t.Errorf("a confined session writes through %v", shared)
				case !confined && !slices.Contains(shared, ".omp/plugins"):
					t.Errorf("an ordinary session does not share omp's plugins: %v", shared)
				}
			}
		})
	}
}
