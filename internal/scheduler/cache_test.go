package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/secretstore"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func writeCacheFixture(t *testing.T, e *testEnv, member domain.MemberID, pool string, size int64) string {
	t.Helper()
	unlock := e.sched.cfg.Homes.LockCaches(member)
	defer unlock()
	path, err := e.sched.cfg.Homes.CachePath(member, pool)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(path, "packages"))
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func requireCacheExists(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Stat(path)
	if want && err != nil {
		t.Fatalf("protected cache disappeared: %v", err)
	}
	if !want && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("eligible cache still exists: %v", err)
	}
}

func TestCachePressureSeparatesRunAndPermanentTerminalPools(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Runtime = &cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)} })
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	runs := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
	terminal := writeCacheFixture(t, e, e.member.ID, "terminal", 4096)
	home, err := e.sched.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(home, ".npm", "_cacache")
	if err = os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, runs, false)
	requireCacheExists(t, terminal, true)
	requireCacheExists(t, legacy, false)
	view, err := e.sched.CacheRetentions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if view[cacheKey(e.member.ID, "runs")].Protected || !view[cacheKey(e.member.ID, "terminal")].Protected {
		t.Fatalf("pool ownership conflated: %+v", view)
	}
	if err := e.sched.StopTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, terminal, false)
	requireCacheExists(t, legacy, false)
}

func TestCachePressurePreservesOnlyActiveRuns(t *testing.T) {
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "cache owner")
	path := writeCacheFixture(t, e, run.HomeMember(), "runs", 4096)
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, path, true)
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatal(err)
	}
	e.waitEnded(t, run.ID)
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, path, false)
}

func TestCacheUnknownSidecarProtectsAllPools(t *testing.T) {
	e := newTestEnv(t, nil)
	path := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
	unknown := filepath.Join(e.sched.cfg.StateDir, "unknown.json")
	if err := os.WriteFile(unknown, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, path, true)
	view, err := e.sched.CacheRetentions(t.Context())
	if err == nil || !view[cacheKey(e.member.ID, "runs")].Protected || view[cacheKey(e.member.ID, "runs")].Error == "" {
		t.Fatalf("unknown owner treated as inactive: %+v, %v", view, err)
	}
}

func TestCacheTerminalCreateGapDoesNotBlockSweepOrLoseData(t *testing.T) {
	e := newTestEnv(t, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	e.rt.createHook = func() { close(entered); <-release }
	result := make(chan error, 1)
	go func() { _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); result <- err }()
	<-entered
	path := filepath.Join(e.sched.cfg.Homes.CacheRoot(), string(e.member.ID), "terminal", "data")
	if err := os.WriteFile(filepath.Join(path, "in-flight"), []byte("creating"), 0o600); err != nil {
		t.Fatal(err)
	}
	// This must return without waiting for the deliberately blocked Create.
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, path, true)
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

// The member cap counts the carried pool beside runs and terminal.
func TestMemberCapIncludesCarriedPool(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Runtime = &cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)} })
	ordinary, _ := e.launchFake(t, "go builder")
	carried, _ := e.launchFake(t, "carried go builder")
	e.confine(carried.ID, true)
	member := ordinary.HomeMember()
	const entry = 1 << 20
	runs := writeCacheFixture(t, e, member, memberhome.CachePoolRuns, int64(memberCacheCap)-3*entry-entry/2)
	pool := writeCacheFixture(t, e, member, memberhome.CarriedCachePool(e.ws.ID), 2*entry)
	write := func(name string, age time.Duration) string {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(name, entry); err != nil {
			t.Fatal(err)
		}
		mtime := time.Now().Add(-age)
		if err := os.Chtimes(name, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return name
	}
	// Runs alone is under the cap; with the carried pool the member is half
	// an entry over, which the oldest entry covers.
	oldest := write(filepath.Join(pool, "go-build", "ab", "oldest-d"), 5*time.Hour)
	newer := write(filepath.Join(runs, "go-build", "cd", "newer-d"), 3*time.Hour)
	e.sched.sweepCaches(t.Context(), false)
	requireCacheExists(t, oldest, false)
	requireCacheExists(t, newer, true)
}

// A pool is kept only for a run that mounts it: an ordinary session keeps
// the runs pool, not a carried pool no session mounts.
func TestOrdinaryRunDoesNotRetainIdleCarriedPools(t *testing.T) {
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "ordinary")
	runs := writeCacheFixture(t, e, run.HomeMember(), memberhome.CachePoolRuns, 4096)
	idle := writeCacheFixture(t, e, run.HomeMember(), memberhome.CarriedCachePool(e.ws.ID), 4096)
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, runs, true)
	requireCacheExists(t, idle, false)
}

// A run's sandbox recorded confined keeps its carried pool, and not the
// runs pool, with no live entry, as after a server restart; a run marked
// but not confined keeps both.
func TestCarriedPoolOwnershipSurvivesARestart(t *testing.T) {
	e := newTestEnv(t, nil)
	confiner := &fakeConfiner{}
	e.sched.SetConfiner(confiner)
	run, _ := e.launchFake(t, "carried")
	member := run.HomeMember()
	carried := cacheKey(member, memberhome.CarriedCachePool(e.ws.ID))
	runs := cacheKey(member, memberhome.CachePoolRuns)
	writeCacheFixture(t, e, member, memberhome.CachePoolRuns, 4096)
	writeCacheFixture(t, e, member, memberhome.CarriedCachePool(e.ws.ID), 4096)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	delete(e.sched.runs, run.ID)
	e.sched.mu.Unlock()
	t.Cleanup(func() {
		e.sched.mu.Lock()
		e.sched.runs[run.ID] = entry
		e.sched.mu.Unlock()
	})
	for _, tc := range []struct {
		name      string
		recorded  carry.Confinement
		keepsRuns bool
	}{
		{"confined", carry.Confinement{Confined: true, Sandbox: "sbx-1"}, false},
		{"marked, not confined", carry.Confinement{Reason: reason.CIWrite, Sandbox: "sbx-2"}, true},
	} {
		if err := confiner.Record(t.Context(), run.ID, tc.recorded); err != nil {
			t.Fatal(err)
		}
		view, err := e.sched.CacheRetentions(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !view[carried].Protected || view[runs].Protected != tc.keepsRuns {
			t.Errorf("%s: carried pool kept %v, runs pool kept %v; want true, %v", tc.name, view[carried].Protected, view[runs].Protected, tc.keepsRuns)
		}
	}
}

func TestProtectedCacheTrimsOldestGoBuildEntriesToMemberCap(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Runtime = &cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)} })
	run, _ := e.launchFake(t, "go builder")
	member := run.HomeMember()
	if _, err := e.sched.EnsureTerminal(t.Context(), member); err != nil {
		t.Fatal(err)
	}
	const entry = 1 << 20
	runs := writeCacheFixture(t, e, member, "runs", int64(memberCacheCap)-3*entry)
	terminal := writeCacheFixture(t, e, member, "terminal", 4096)
	write := func(name string, size int64, age time.Duration) string {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(name, size); err != nil {
			t.Fatal(err)
		}
		mtime := time.Now().Add(-age)
		if err := os.Chtimes(name, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return name
	}
	// The member is one entry and 4096 bytes over the cap; the two oldest
	// entries, one per pool, cover that.
	oldest := write(filepath.Join(runs, "go-build", "ab", "oldest-d"), entry, 5*time.Hour)
	older := write(filepath.Join(terminal, "go-build", "cd", "older-a"), entry, 4*time.Hour)
	newer := write(filepath.Join(runs, "go-build", "ab", "newer-d"), entry, 3*time.Hour)
	inUse := write(filepath.Join(runs, "go-build", "ab", "in-use-a"), entry, disk.GoBuildInUseAge-time.Minute)
	other := write(filepath.Join(runs, "go-build", "ab", "other"), 0, 6*time.Hour)
	e.sched.sweepCaches(t.Context(), false)
	requireCacheExists(t, oldest, false)
	requireCacheExists(t, older, false)
	for _, kept := range []string{newer, inUse, other} {
		requireCacheExists(t, kept, true)
	}

	// Disk pressure removes every entry outside the in-use window, including
	// directory entries, never follows a symlinked shard or cache, and does
	// not let the unreadable terminal cache stop the runs cache's trim.
	executable := filepath.Join(runs, "go-build", "ef", "executable-d")
	write(filepath.Join(executable, "tool"), entry, 6*time.Hour)
	fuzz := filepath.Join(runs, "go-build", "fuzz", "svc-a")
	write(filepath.Join(fuzz, "corpus"), 0, 6*time.Hour)
	old := time.Now().Add(-6 * time.Hour)
	for _, dir := range []string{executable, fuzz} {
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	victim := write(filepath.Join(outside, "victim-d"), 0, 6*time.Hour)
	shardVictim := write(filepath.Join(outside, "ab", "victim-d"), 0, 6*time.Hour)
	if err := os.Symlink(outside, filepath.Join(runs, "go-build", "12")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(terminal, "go-build")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(terminal, "go-build")); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, newer, false)
	requireCacheExists(t, executable, false)
	for _, kept := range []string{inUse, other, fuzz, victim, shardVictim, filepath.Join(runs, "packages"), filepath.Join(terminal, "packages")} {
		requireCacheExists(t, kept, true)
	}
}

func TestCachePoolBudgetAndAgeReclaimWithoutPressure(t *testing.T) {
	for _, age := range []bool{false, true} {
		t.Run(map[bool]string{false: "pool bytes", true: "inactive age"}[age], func(t *testing.T) {
			e := newTestEnv(t, nil)
			size := int64(cachePoolTarget + 1)
			if age {
				size = 4096
			}
			path := writeCacheFixture(t, e, e.member.ID, "runs", size)
			if age {
				e.sched.cfg.Now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
			}
			e.sched.sweepCaches(t.Context(), false)
			requireCacheExists(t, path, false)
		})
	}
}

func TestCacheDiskAdmissionCleansOnceThenRemeasures(t *testing.T) {
	e := newTestEnv(t, nil)
	path := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
	calls := 0
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		calls++
		free := uint64(1)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			free = 80 << 30
		}
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free}, nil
	}
	release, err := e.sched.reserveCapacity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	if calls < 2 {
		t.Fatalf("capacity probes = %d, want a probe before and after cleanup", calls)
	}
	requireCacheExists(t, path, false)
}

func TestCacheDefaultsRespectExplicitToolPathsAndHome(t *testing.T) {
	e := newTestEnv(t, nil)
	e.ws.Environment.Variables = map[string]string{"npm_config_cache": "/custom/npm", "PIP_CACHE_DIR": "", "XDG_CACHE_HOME": "/custom/xdg", "PATH": "/custom/bin"}
	plan, err := e.sched.BuildEnvironmentPlan(t.Context(), nil, e.ws, e.member, harness.Profile{}, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"npm_config_cache": "/custom/npm", "PIP_CACHE_DIR": "", "XDG_CACHE_HOME": "/custom/xdg", "HOME": "/root", "PATH": "/root/.local/bin:/custom/bin", "UV_CACHE_DIR": "/cloudfield-cache/uv"} {
		if plan.Env[key] != want {
			t.Fatalf("%s = %q, want %q", key, plan.Env[key], want)
		}
	}
}

func TestDeletedMemberImageFailureRetainsDiscoverableRetry(t *testing.T) {
	e := newTestEnv(t, nil)
	path := writeCacheFixture(t, e, e.member.ID, "terminal", 4096)
	tag := memberImageRepo(e.member.ID) + ":obsolete"
	e.rt.images = map[string]string{tag: "image"}
	e.rt.removeImageErr = errors.New("test: daemon unreachable")
	if err := e.db.DeleteMember(t.Context(), e.member.ID, ""); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, path, false)
	info, err := e.sched.cfg.Homes.ReadCache(e.member.ID, "terminal")
	if err != nil || info.CleanupError == "" || !e.rt.hasImage(tag) {
		t.Fatalf("failed image retry lost: %+v, %v", info, err)
	}
	e.rt.removeImageErr = nil
	e.sched.sweepCaches(t.Context(), false)
	if e.rt.hasImage(tag) {
		t.Fatal("normal maintenance did not retry removed-member image")
	}
	info, err = e.sched.cfg.Homes.ReadCache(e.member.ID, "terminal")
	if err != nil || info.CleanupError != "" {
		t.Fatalf("successful retry status: %+v, %v", info, err)
	}
}

func TestPeriodicImagesProtectEveryCurrentReference(t *testing.T) {
	e := newTestEnv(t, nil)
	repo := memberImageRepo(e.member.ID)
	base, browser, saved, terminal, obsolete := repo+":base", repo+":browser", repo+":saved", repo+":terminal", repo+":old"
	e.rt.images = map[string]string{base: "base", browser: "browser", saved: "saved", terminal: "terminal", obsolete: "old", "unrelated:latest": "unrelated"}
	e.sched.cfg.StandardImage, e.sched.cfg.BrowserImage = base, browser
	if err := e.db.UpdateMemberImage(t.Context(), e.member.ID, terminal); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.UpdateMemberImage(t.Context(), e.member.ID, saved); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), false)
	for _, tag := range []string{base, browser, saved, terminal, "unrelated:latest"} {
		if !e.rt.hasImage(tag) {
			t.Fatalf("current or unrelated image removed: %s", tag)
		}
	}
	if e.rt.hasImage(obsolete) {
		t.Fatal("obsolete exact member tag not removed")
	}
}

func TestUpdaterCreationMarkerPreservesUnknownRuntimeAndRetriesExited(t *testing.T) {
	e := newTestEnv(t, nil)
	path := writeCacheFixture(t, e, e.member.ID, "terminal", 4096)
	key := "harness-update-" + string(e.member.ID) + "-fake"
	if err := e.sched.cfg.Homes.AddCacheOwner(e.member.ID, "terminal", key); err != nil {
		t.Fatal(err)
	}
	cid, err := e.rt.Create(t.Context(), runtime.Spec{Image: "fake", CreationKey: key, Command: []string{"sh", "-c", "npm install -g @anthropic-ai/claude-code"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.rt.Start(t.Context(), cid); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, path, true)
	if err := e.rt.Stop(context.Background(), cid, 0); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, path, false)
	if _, err := e.rt.FindByCreationKey(t.Context(), key); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("exited updater retained: %v", err)
	}
}

type cacheImageRuntime struct {
	*fakeRuntime
	env  map[string]string
	err  error
	user string
}

func (r *cacheImageRuntime) ImageCacheEnvironment(context.Context, string) (map[string]string, error) {
	return r.env, r.err
}

func (r *cacheImageRuntime) ImageUser(context.Context, string) (string, error) {
	return r.user, nil
}

// slowWaitRuntime answers Wait later than a busy Docker daemon would.
type slowWaitRuntime struct{ *cacheImageRuntime }

func (r slowWaitRuntime) Wait(ctx context.Context, id runtime.ID) (runtime.ExitStatus, error) {
	select {
	case <-time.After(100 * time.Millisecond):
	case <-ctx.Done():
		return runtime.ExitStatus{}, ctx.Err()
	}
	return r.cacheImageRuntime.Wait(ctx, id)
}

func TestSlowRuntimeDoesNotKeepAStoppedTerminalsCache(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Runtime = slowWaitRuntime{&cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)}}
	})
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	terminal := writeCacheFixture(t, e, e.member.ID, "terminal", 4096)
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, terminal, true)
	if err := e.sched.StopTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), true)
	requireCacheExists(t, terminal, false)
}

type cacheConfigReadFailure struct{ store.Store }

func (s cacheConfigReadFailure) ListWorkspaces(context.Context) ([]*domain.Workspace, error) {
	return nil, errors.New("configuration unavailable")
}

func TestLegacyCacheExplicitChoicesSurviveInactiveSweep(t *testing.T) {
	for _, source := range []string{"image", "idle workspace edit", "idle workspace secret", "profile plan"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			var rt *cacheImageRuntime
			e := newTestEnv(t, func(cfg *Config) {
				rt = &cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), user: "1000:1000"}
				cfg.Runtime = rt
			})
			home, err := e.sched.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			explicit := "/home/cloudfield/.cache/uv"
			switch source {
			case "image":
				rt.env = map[string]string{"UV_CACHE_DIR": explicit}
			case "idle workspace edit":
				// No plan has ever been built: GC must consult current storage.
				e.ws.Environment.Variables["UV_CACHE_DIR"] = explicit
				if err = e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
					t.Fatal(err)
				}
			case "idle workspace secret":
				// An imported .env stores its values as secrets.
				e.sched.cfg.Secrets = secretstore.New(t.TempDir())
				if err = e.sched.cfg.Secrets.Put(e.ws.ID, map[string]string{"UV_CACHE_DIR": explicit}); err != nil {
					t.Fatal(err)
				}
			case "profile plan":
				_, err = e.sched.BuildEnvironmentPlan(t.Context(), nil, e.ws, e.member,
					harness.Profile{Env: map[string]string{"UV_CACHE_DIR": explicit}}, EnvironmentPurposeRun)
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, rel := range []string{".cache/uv", ".cache/pip", ".local/bin", ".config", ".ssh"} {
				dir := filepath.Join(home, rel)
				if err = os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(dir, "keep"), []byte("data"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			managed := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
			e.sched.cfg.Now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
			e.sched.sweepCaches(t.Context(), false)
			requireCacheExists(t, managed, false)
			requireCacheExists(t, filepath.Join(home, ".cache/pip"), false)
			for _, rel := range []string{".cache/uv/keep", ".local/bin/keep", ".config/keep", ".ssh/keep"} {
				requireCacheExists(t, filepath.Join(home, rel), true)
			}
			// A fresh manager has only the on-disk protection record.
			restarted, err := memberhome.New(e.sched.cfg.Homes.Root(), e.sched.cfg.Homes.CacheRoot(), nil)
			if err != nil {
				t.Fatal(err)
			}
			unlock := restarted.LockCaches(e.member.ID)
			err = restarted.RemoveLegacyCaches(t.Context(), e.member.ID)
			unlock()
			if err != nil {
				t.Fatal(err)
			}
			requireCacheExists(t, filepath.Join(home, ".cache/uv/keep"), true)
		})
	}
}

func TestLegacyCacheConfigurationFailurePreservesHomeOnly(t *testing.T) {
	for _, failure := range []string{"store", "image", "unsupported inspection"} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			var rt *cacheImageRuntime
			e := newTestEnv(t, func(cfg *Config) {
				if failure != "unsupported inspection" {
					rt = &cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)}
					cfg.Runtime = rt
				}
			})
			switch failure {
			case "store":
				e.sched.cfg.Store = cacheConfigReadFailure{e.db}
			case "image":
				rt.err = errors.New("image unavailable")
			}
			home, err := e.sched.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			legacy := filepath.Join(home, ".cache/uv")
			if err = os.MkdirAll(legacy, 0o700); err != nil {
				t.Fatal(err)
			}
			managed := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
			const unrelated = "unrelated cleanup failure"
			if markerErr := e.sched.cfg.Homes.SetCacheCleanupError(e.member.ID, "terminal", unrelated); markerErr != nil {
				t.Fatal(markerErr)
			}
			e.sched.sweepCaches(t.Context(), true)
			requireCacheExists(t, managed, false)
			requireCacheExists(t, legacy, true)
			failed, readErr := e.sched.cfg.Homes.ReadCache(e.member.ID, "terminal")
			if readErr != nil || !strings.Contains(failed.CleanupError, unrelated) {
				t.Fatalf("configuration failure erased another cleanup error: %+v, %v", failed, readErr)
			}
			if rt == nil {
				if err = e.sched.Close(); err != nil {
					t.Fatal(err)
				}
				rt = &cacheImageRuntime{fakeRuntime: e.rt}
				e.sched = e.newScheduler(t, rt, newFakePTY())
			}
			e.sched.cfg.Store = e.db
			rt.err = nil
			e.sched.sweepCaches(t.Context(), true)
			requireCacheExists(t, legacy, false)
			restarted, restartErr := memberhome.New(e.sched.cfg.Homes.Root(), e.sched.cfg.Homes.CacheRoot(), nil)
			if restartErr != nil {
				t.Fatal(restartErr)
			}
			recovered, recoveryErr := restarted.ReadCache(e.member.ID, "terminal")
			if recoveryErr != nil || recovered.CleanupError != unrelated {
				t.Fatalf("successful retry retained its error or cleared another operation: %+v, %v", recovered, recoveryErr)
			}
		})
	}
}

func TestCacheDefaultsPreserveImageSettingsWithExplicitPlanPrecedence(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Runtime = &cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), env: map[string]string{
			"npm_config_cache": "/image/npm", "PIP_CACHE_DIR": "", "GOCACHE": "/image/go",
			"YARN_CACHE_FOLDER": "/image/yarn",
			"SECRET_TOKEN":      "never-copy", "HOME": "/image/home",
		}}
	})
	e.ws.Environment.Variables["GOCACHE"] = "/workspace/go"
	plan, err := e.sched.BuildEnvironmentPlan(t.Context(), nil, e.ws, e.member,
		harness.Profile{Env: map[string]string{"UV_CACHE_DIR": "/profile/uv"}}, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"npm_config_cache": "/image/npm", "PIP_CACHE_DIR": "", "GOCACHE": "/workspace/go",
		"UV_CACHE_DIR": "/profile/uv", "GOMODCACHE": "/cloudfield-cache/go-mod", "HOME": "/root",
		"BUN_INSTALL_CACHE_DIR": "/cloudfield-cache/bun", "YARN_CACHE_FOLDER": "/image/yarn", "npm_config_store_dir": "/cloudfield-cache/pnpm",
	} {
		if got := plan.Env[key]; got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
	if _, copied := plan.Env["SECRET_TOKEN"]; copied {
		t.Fatal("unrelated image environment leaked into plan")
	}
}

func TestCacheReadDoesNotCreateMissingPools(t *testing.T) {
	e := newTestEnv(t, nil)
	view, err := e.sched.CacheRetentions(t.Context())
	if err != nil || len(view) != 0 {
		t.Fatalf("read of unused cache = %+v, %v", view, err)
	}
	if _, err := os.Stat(e.sched.cfg.Homes.CacheRoot()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retention read created cache root: %v", err)
	}
}

func TestCacheTotalTargetReclaimsEligiblePoolsOnly(t *testing.T) {
	e := newTestEnv(t, nil)
	paths := make([]string, 0, 5)
	for _, name := range []string{"one", "two", "three", "four", "five"} {
		member := &domain.Member{DisplayName: name, PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
		if err := e.db.CreateMember(t.Context(), member); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, writeCacheFixture(t, e, member.ID, "runs", 7<<29))
	}
	e.sched.sweepCaches(t.Context(), false)
	remaining := 0
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			remaining++
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if remaining != 4 {
		t.Fatalf("17.5GiB inactive pools retained = %d, want four 3.5GiB pools", remaining)
	}
}

func TestCacheDiskPressureNeverEvictsActiveWorkOrLoops(t *testing.T) {
	e := newTestEnv(t, nil)
	run, container := e.launchFake(t, "keep working under disk pressure")
	path := writeCacheFixture(t, e, run.HomeMember(), "runs", 4096)
	calls := 0
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		calls++
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 1}, nil
	}
	if _, err := e.sched.reserveCapacity(t.Context()); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("pressure with only protected data = %v, want refusal", err)
	}
	if calls < 2 || calls > 8 {
		t.Fatalf("pressure retried %d probes, want a single bounded pass", calls)
	}
	requireCacheExists(t, path, true)
	container.mu.Lock()
	state := container.state
	container.mu.Unlock()
	if state != "running" {
		t.Fatalf("cache pressure changed active process to %s", state)
	}
}

func TestMemberDeletionExcludesEnsureAcrossStoppedTerminalCallback(t *testing.T) {
	e := newTestEnv(t, nil)
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	stopped := make(chan error, 1)
	go func() {
		stopped <- e.sched.WithStoppedTerminal(t.Context(), e.member.ID, func() error {
			close(entered)
			if lock := e.sched.terminalLock(e.member.ID); lock.TryLock() {
				lock.Unlock()
				return errors.New("terminal lifecycle lock released before deletion callback")
			}
			<-release
			unlock := e.sched.cfg.Homes.LockCaches(e.member.ID)
			defer unlock()
			if err := e.sched.cfg.Homes.SetCacheCleanupError(e.member.ID, "terminal", ""); err != nil {
				return err
			}
			if err := e.db.DeleteMember(t.Context(), e.member.ID, ""); err != nil {
				return err
			}
			return e.sched.cfg.Homes.Remove(t.Context(), e.member.ID)
		})
	}()
	<-entered
	ensuring, ensured := make(chan struct{}), make(chan error, 1)
	go func() {
		close(ensuring)
		_, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
		ensured <- err
	}()
	<-ensuring
	close(release)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if err := <-ensured; err == nil {
		t.Fatal("terminal provisioned after the member deletion boundary")
	}
	if _, err := e.rt.FindByCreationKey(t.Context(), terminalCreationKey(e.member.ID)); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("removed member retained a newly created terminal: %v", err)
	}
	info, err := e.sched.cfg.Homes.ReadCache(e.member.ID, "terminal")
	if err != nil || info.MetadataError != "" {
		t.Fatalf("deleted member retry key lost: %+v, %v", info, err)
	}
}

func TestStoppedTerminalFailureDoesNotRunDeletionCallback(t *testing.T) {
	e := newTestEnv(t, nil)
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.rt.stopErr = errors.New("runtime stop unavailable")
	called := false
	err := e.sched.WithStoppedTerminal(t.Context(), e.member.ID, func() error { called = true; return nil })
	if err == nil || called {
		t.Fatalf("failed terminal stop: err=%v callback=%v", err, called)
	}
	if _, err := e.db.GetMember(t.Context(), e.member.ID); err != nil {
		t.Fatalf("member removed despite failed stop: %v", err)
	}
}

func TestLegacyCacheExplicitPathBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		uv, pip     bool
		link        bool
	}{
		{name: "exact", value: "/root/.cache/uv", uv: true},
		{name: "ancestor", value: "/root/.cache", uv: true, pip: true},
		{name: "descendant", value: "/root/.cache/uv/custom", uv: true},
		{name: "sibling prefix", value: "/root/.cache/uv-other"},
		{name: "outside home prefix", value: "/root-other/.cache/uv"},
		{name: "symlink alias", value: "/root/cache-alias", uv: true, pip: true, link: true},
		{name: "relative unknown", value: ".cache/uv", uv: true, pip: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(cfg *Config) {
				cfg.Runtime = &cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), env: map[string]string{"UV_CACHE_DIR": tc.value}}
			})
			home, err := e.sched.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, rel := range []string{".cache/uv", ".cache/pip"} {
				if err = os.MkdirAll(filepath.Join(home, rel), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.link {
				if err = os.Symlink(".cache/uv", filepath.Join(home, "cache-alias")); err != nil {
					t.Fatal(err)
				}
			}
			e.sched.sweepCaches(t.Context(), true)
			requireCacheExists(t, filepath.Join(home, ".cache/uv"), tc.uv)
			requireCacheExists(t, filepath.Join(home, ".cache/pip"), tc.pip)
		})
	}
}

func TestSweepRemovesUnusedStandardImages(t *testing.T) {
	e := newTestEnv(t, nil)
	repo := "registry.example/cloudfield-standard"
	current, old, busy := repo+":v2", repo+":v1", repo+":v0"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = current, current
	e.rt.images = map[string]string{current: "image", old: "image", busy: "image", "registry.example/other:v1": "image"}
	e.rt.holdImage(busy, true)
	writeImageRecord(t, e, old, busy)
	e.sched.sweepCaches(t.Context(), false)
	if !e.rt.hasImage(current) || !e.rt.hasImage(busy) || !e.rt.hasImage("registry.example/other:v1") {
		t.Fatal("sweep removed a current, in-use or unrelated image")
	}
	if e.rt.hasImage(old) {
		t.Fatal("sweep kept an unused standard image tag")
	}
}

// Another server on the same Docker daemon may run any browser tag; only
// the ones Docker created a companion from for this server are its to remove.
func TestSweepRemovesOnlyRecordedBrowserImages(t *testing.T) {
	e := newTestEnv(t, nil)
	repo := "registry.example/cloudfield-browser"
	current, recorded, other := repo+":v0.3.0", repo+":v0.2.0", repo+":v0.1.0"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = "registry.example/cloudfield-standard:v2", "registry.example/cloudfield-standard:v2"
	e.sched.cfg.BrowserImage, e.sched.cfg.DefaultBrowserImage = current, current
	e.rt.images = map[string]string{current: "image", recorded: "image", other: "image"}
	writeImageRecord(t, e, recorded)
	e.sched.sweepCaches(t.Context(), false)
	if e.rt.hasImage(recorded) {
		t.Fatal("sweep kept an unused browser tag this server recorded")
	}
	if !e.rt.hasImage(current) || !e.rt.hasImage(other) {
		t.Fatalf("sweep removed the current or an unrecorded browser tag: %v", e.rt.images)
	}
	if got := readImageRecord(t, e); got != "registry.example/cloudfield-standard:v2\n" {
		t.Fatalf("record = %q, want the removed browser tag dropped", got)
	}
}

func writeImageRecord(t *testing.T, e *testEnv, tags ...string) {
	t.Helper()
	data := ""
	for _, tag := range tags {
		data += tag + "\n"
	}
	if err := os.WriteFile(filepath.Join(e.sched.cfg.StateDir, "default-images"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readImageRecord(t *testing.T, e *testEnv) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.sched.cfg.StateDir, "default-images"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Another server on the same Docker daemon runs tags of the same
// repository; only the tags this server recorded are its to remove.
func TestSweepKeepsStandardImagesThisServerNeverRan(t *testing.T) {
	e := newTestEnv(t, nil)
	repo := "registry.example/cloudfield-standard"
	current, other := repo+":v2", repo+":v1"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = current, current
	e.rt.images = map[string]string{current: "image", other: "image"}
	e.sched.sweepCaches(t.Context(), false)
	if !e.rt.hasImage(other) {
		t.Fatal("first sweep removed a tag this server never ran")
	}
	if got := readImageRecord(t, e); got != current+"\n" {
		t.Fatalf("record = %q, want only the image this server runs", got)
	}
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = repo+":v3", repo+":v3"
	e.rt.images[repo+":v3"] = "image"
	e.sched.sweepCaches(t.Context(), false)
	if e.rt.hasImage(current) {
		t.Fatal("sweep kept the replaced image this server ran")
	}
	if !e.rt.hasImage(other) {
		t.Fatal("sweep removed a tag this server never ran")
	}
	if got := readImageRecord(t, e); got != repo+":v3\n" {
		t.Fatalf("record = %q, want the removed tag dropped", got)
	}
}

func TestSweepSeedsTheRecordFromThisServersReferences(t *testing.T) {
	e := newTestEnv(t, nil)
	repo := "registry.example/cloudfield-standard"
	current, previous := repo+":v2", repo+":v1"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = current, current
	e.rt.images = map[string]string{current: "image", previous: "image"}
	if err := e.db.PutTerminal(t.Context(), &domain.Terminal{Member: e.member.ID, Image: previous}); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), false)
	if got := readImageRecord(t, e); got != previous+"\n"+current+"\n" {
		t.Fatalf("record = %q, want the terminal's image seeded", got)
	}
}

func TestCustomStandardImageServerSweepsNoDefaultImage(t *testing.T) {
	e := newTestEnv(t, nil)
	repo := "registry.example/cloudfield-standard"
	def, other := repo+":v2", repo+":v1"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = "busybox:1.36", def
	e.rt.images = map[string]string{def: "image", other: "image", "busybox:1.36": "image"}
	e.sched.sweepCaches(t.Context(), false)
	if len(e.rt.images) != 3 {
		t.Fatalf("a custom-image server removed default images: %v", e.rt.images)
	}
	if got := readImageRecord(t, e); got != "" {
		t.Fatalf("record = %q, want nothing recorded", got)
	}
}

func TestSweepRemovesNothingWithAnUnreadableRecord(t *testing.T) {
	e := newTestEnv(t, nil)
	repo := "registry.example/cloudfield-standard"
	current, old := repo+":v2", repo+":v1"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = current, current
	e.rt.images = map[string]string{current: "image", old: "image"}
	writeImageRecord(t, e, old, "not a tag")
	e.sched.sweepCaches(t.Context(), false)
	if !e.rt.hasImage(old) {
		t.Fatal("sweep removed an image while its record was unreadable")
	}
	if got := readImageRecord(t, e); got != old+"\nnot a tag\n" {
		t.Fatalf("record = %q, want it left for a person to inspect", got)
	}
}

func TestSweepRemovesNothingWithATruncatedRecordLine(t *testing.T) {
	e := newTestEnv(t, nil)
	repo := "registry.example/cloudfield-standard"
	current, old := repo+":v2", repo+":v1"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = current, current
	e.rt.images = map[string]string{current: "image", old: "image"}
	writeImageRecord(t, e, old, repo+":")
	e.sched.sweepCaches(t.Context(), false)
	if !e.rt.hasImage(old) {
		t.Fatal("sweep removed an image while its record held a truncated line")
	}
}

// vmTaggedRuntime keeps its own image store, as the VM runtime does under
// the server's data directory; its embedded fakeRuntime is the shared
// Docker daemon.
type vmTaggedRuntime struct {
	*fakeRuntime
	tags []string
}

func (r *vmTaggedRuntime) VMImageTags(repo string) ([]string, error) {
	var out []string
	for _, tag := range r.tags {
		if strings.HasPrefix(tag, repo+":") {
			out = append(out, tag)
		}
	}
	return out, nil
}

func (r *vmTaggedRuntime) UntagVMImage(tag string) error {
	r.tags = slices.DeleteFunc(r.tags, func(t string) bool { return t == tag })
	return nil
}

func TestSweepUntagsUnusedTagsOfThisServersVMStoreOnlyThere(t *testing.T) {
	e := newTestEnv(t, nil)
	repo, browserRepo := "registry.example/cloudfield-standard", "registry.example/cloudfield-browser"
	digested := repo + ":v1@sha256:" + strings.Repeat("a", 64)
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = repo+":v2", repo+":v2"
	e.sched.cfg.BrowserImage, e.sched.cfg.DefaultBrowserImage = browserRepo+":v0.2.0", browserRepo+":v0.2.0"
	e.rt.images = map[string]string{repo + ":v1": "image", repo + ":v2": "image", browserRepo + ":v0.1.0": "image"}
	vms := &vmTaggedRuntime{fakeRuntime: e.rt, tags: []string{repo + ":v1", digested, repo + ":v2", browserRepo + ":v0.1.0", browserRepo + ":v0.2.0", "registry.example/other:v1"}}
	e.sched.cfg.Runtime = vms
	e.sched.sweepCaches(t.Context(), false)
	if want := []string{repo + ":v2", browserRepo + ":v0.2.0", "registry.example/other:v1"}; !slices.Equal(vms.tags, want) {
		t.Fatalf("VM store tags = %v, want %v", vms.tags, want)
	}
	if !e.rt.hasImage(repo+":v1") || !e.rt.hasImage(browserRepo+":v0.1.0") {
		t.Fatal("sweep removed another server's Docker copy of a tag this server had only in its VM store")
	}
	if got := readImageRecord(t, e); got != repo+":v2\n" {
		t.Fatalf("record = %q, want only the image this server runs", got)
	}
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = repo+":v3", repo+":v3"
	e.sched.cfg.BrowserImage, e.sched.cfg.DefaultBrowserImage = browserRepo+":v0.3.0", browserRepo+":v0.3.0"
	vms.tags = append(vms.tags, repo+":v3", browserRepo+":v0.3.0")
	e.sched.sweepCaches(t.Context(), false)
	if want := []string{"registry.example/other:v1", repo + ":v3", browserRepo + ":v0.3.0"}; !slices.Equal(vms.tags, want) {
		t.Fatalf("VM store tags after an upgrade with a record = %v, want %v", vms.tags, want)
	}
	if e.rt.hasImage(repo + ":v2") {
		t.Fatal("sweep kept the replaced Docker image this server recorded")
	}
	if got := readImageRecord(t, e); got != repo+":v3\n" {
		t.Fatalf("record = %q, want the removed tag dropped", got)
	}
}

func TestSweepKeepsCustomAndLocalBrowserImages(t *testing.T) {
	e := newTestEnv(t, nil)
	e.sched.cfg.BrowserImage, e.sched.cfg.DefaultBrowserImage = "custom.example/browser:v1", "cloudfield/browser:test"
	e.rt.images = map[string]string{"custom.example/browser:v1": "image", "custom.example/browser:v0": "image", "cloudfield/browser:old": "image"}
	e.sched.sweepCaches(t.Context(), false)
	if len(e.rt.images) != 3 {
		t.Fatalf("sweep removed a custom or locally built browser image: %v", e.rt.images)
	}
}

func TestSweepKeepsPinnedBrowserImageRepo(t *testing.T) {
	e := newTestEnv(t, nil)
	repo := "registry.example/cloudfield-browser"
	def, old := repo+":v0.2.0", repo+":v0.1.0"
	for _, pinned := range []string{"sha256:0123456789abcdef", repo + "@sha256:0123456789abcdef"} {
		e.sched.cfg.BrowserImage, e.sched.cfg.DefaultBrowserImage = pinned, def
		e.rt.images = map[string]string{def: "image", old: "image"}
		e.sched.sweepCaches(t.Context(), false)
		if !e.rt.hasImage(old) || !e.rt.hasImage(def) {
			t.Fatalf("sweep removed a browser tag while %s is pinned", pinned)
		}
	}
}

// Disk reclaim removes what closed and sleeping sessions keep, so a launch
// the server tries again by itself measures once and reclaims nothing.
func TestALaunchTriedAgainUnaskedReclaimsNoDisk(t *testing.T) {
	e := newTestEnv(t, nil)
	calls := 0
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		calls++
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 1}, nil
	}
	if _, err := e.sched.reserveLaunch(t.Context(), "", true, nil); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("a retry under disk pressure = %v, want the refusal", err)
	}
	if calls != 1 {
		t.Fatalf("a retry measured the disk %d times, want once and no reclaim pass", calls)
	}
	// One that may reclaim says so when it does, and measures again.
	calls, reclaims := 0, 0
	if _, err := e.sched.reserveLaunch(t.Context(), "", true, func() { reclaims++ }); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("a retry that may reclaim, with nothing to reclaim = %v, want the refusal", err)
	}
	if reclaims != 1 || calls < 2 {
		t.Fatalf("a retry that may reclaim reclaimed %d times and measured the disk %d times, want one reclaim and a fresh measurement", reclaims, calls)
	}
}

// A server on the cloudfield-* names sweeps the cloudfield-* tags of the images
// it ran before the update too, and keeps one a terminal row, a container or
// the current version under the other name still uses.
func TestSweepCoversBothNamesOfTheSessionImages(t *testing.T) {
	e := newTestEnv(t, nil)
	host := "registry.example/"
	current := host + "cloudfield-standard:v2"
	twin, unused, kept, busy := host+"cloudfield-standard:v2", host+"cloudfield-standard:v0", host+"cloudfield-standard:v1", host+"cloudfield-standard:v0.5"
	oldBrowser, newBrowser := host+"cloudfield-browser:v1.0.0", host+"cloudfield-browser:v1.0.1"
	unusedNew := host + "cloudfield-standard:v0"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = current, current
	e.sched.cfg.BrowserImage, e.sched.cfg.DefaultBrowserImage = newBrowser, newBrowser
	e.rt.images = map[string]string{current: "image", twin: "image", unused: "image", kept: "image", busy: "image", oldBrowser: "image", newBrowser: "image", unusedNew: "image"}
	e.rt.holdImage(busy, true)
	if err := e.db.PutTerminal(t.Context(), &domain.Terminal{Member: e.member.ID, Image: kept}); err != nil {
		t.Fatal(err)
	}
	writeImageRecord(t, e, unused, kept, busy, unusedNew, oldBrowser)
	e.sched.sweepCaches(t.Context(), false)
	for _, image := range []string{current, twin, kept, busy, newBrowser} {
		if !e.rt.hasImage(image) {
			t.Errorf("sweep removed %s, which is current, the other name of the current tag, in use or not this version's browser", image)
		}
	}
	for _, image := range []string{unused, unusedNew, oldBrowser} {
		if e.rt.hasImage(image) {
			t.Errorf("sweep kept the unused recorded image %s", image)
		}
	}
}

func TestSweepSeedsTheRecordFromTheOtherNameToo(t *testing.T) {
	e := newTestEnv(t, nil)
	host := "registry.example/"
	current, previous := host+"cloudfield-standard:v2", host+"cloudfield-standard:v1"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = current, current
	e.sched.cfg.ImageAliases = []runtime.ImageAlias{{Name: current, Legacy: host + "cloudfield-standard:v2"}}
	e.rt.images = map[string]string{current: "image", previous: "image"}
	if err := e.db.PutTerminal(t.Context(), &domain.Terminal{Member: e.member.ID, Image: previous}); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), false)
	if got := readImageRecord(t, e); got != previous+"\n"+host+"cloudfield-standard:v2\n"+current+"\n" {
		t.Fatalf("record = %q, want the terminal's cloudfield-* image seeded and the current tag under both names", got)
	}
	if err := e.db.PutTerminal(t.Context(), &domain.Terminal{Member: e.member.ID, Image: current}); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), false)
	if e.rt.hasImage(previous) {
		t.Fatal("sweep kept the cloudfield-* image nothing references any more")
	}
}

// Docker keeps an cloudfield-* tag beside each cloudfield-* one it pulls; the
// sweep after an update removes both.
func TestSweepRemovesTheLegacyTagKeptBesideAPreviousVersion(t *testing.T) {
	e := newTestEnv(t, nil)
	host := "registry.example/"
	previous, current := host+"cloudfield-standard:v1", host+"cloudfield-standard:v2"
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = previous, previous
	e.sched.cfg.ImageAliases = []runtime.ImageAlias{{Name: previous, Legacy: host + "cloudfield-standard:v1"}}
	e.rt.images = map[string]string{previous: "old", host + "cloudfield-standard:v1": "old"}
	e.sched.sweepCaches(t.Context(), false)
	e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = current, current
	e.sched.cfg.ImageAliases = []runtime.ImageAlias{{Name: current, Legacy: host + "cloudfield-standard:v2"}}
	e.rt.images[current], e.rt.images[host+"cloudfield-standard:v2"] = "new", "new"
	e.sched.sweepCaches(t.Context(), false)
	for _, image := range []string{previous, host + "cloudfield-standard:v1"} {
		if e.rt.hasImage(image) {
			t.Errorf("sweep kept %s after the update", image)
		}
	}
}

// The two names of a previous release are one image: the sweep keeps both
// while either is used, even by a container Docker would let it untag one
// name under, and removes both once nothing uses them.
func TestSweepKeepsOrRemovesBothNamesTogether(t *testing.T) {
	host := "registry.example/"
	legacy, cloudfield, current := host+"cloudfield-standard:v1", host+"cloudfield-standard:v1", host+"cloudfield-standard:v2"
	for _, c := range []struct {
		name string
		use  func(*testing.T, *testEnv)
		kept bool
	}{
		{"a terminal row uses the new name", func(t *testing.T, e *testEnv) {
			if err := e.db.PutTerminal(t.Context(), &domain.Terminal{Member: e.member.ID, Image: cloudfield}); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a container uses the new name", func(_ *testing.T, e *testEnv) { e.rt.holdImage(cloudfield, true) }, true},
		{"nothing uses either", func(*testing.T, *testEnv) {}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTestEnv(t, nil)
			e.sched.cfg.StandardImage, e.sched.cfg.DefaultStandardImage = current, current
			e.rt.images = map[string]string{legacy: "old", cloudfield: "old", current: "new"}
			e.rt.imageLabels = map[string]map[string]string{}
			writeImageRecord(t, e, legacy, cloudfield)
			c.use(t, e)
			e.sched.sweepCaches(t.Context(), false)
			if e.rt.hasImage(legacy) != c.kept || e.rt.hasImage(cloudfield) != c.kept {
				t.Fatalf("%s present = %v, %s present = %v; want both %v", legacy, e.rt.hasImage(legacy), cloudfield, e.rt.hasImage(cloudfield), c.kept)
			}
			if recorded := strings.Contains(readImageRecord(t, e), legacy); recorded != c.kept {
				t.Fatalf("record = %q; want %s recorded = %v", readImageRecord(t, e), legacy, c.kept)
			}
		})
	}
}
