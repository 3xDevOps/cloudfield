package gitengine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestExtraKeysListRetainedHistoryOnlyOnRequest(t *testing.T) {
	e := newUnitEngine(t)
	for _, name := range []string{"run-a-r1", "run-a-r2" + snapshotStoreSuffix, "run-a-r2", "run-a-r3" + snapshotStoreSuffix, "run-ab-r1"} {
		if err := os.MkdirAll(filepath.Join(e.cfg.CheckoutsDir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for history, want := range map[bool][]domain.RunID{false: {"run-a-r1", "run-a-r2"}, true: {"run-a-r1", "run-a-r2", "run-a-r3"}} {
		got, err := e.extraKeys("run-a", history)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("extraKeys(history=%v) = %v, %v; want %v", history, got, err, want)
		}
	}
}

func TestExtraKeysReportAnUnreadableCheckoutsDir(t *testing.T) {
	e := newUnitEngine(t)
	if err := os.WriteFile(e.cfg.CheckoutsDir+"-file", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.cfg.CheckoutsDir += "-file"
	if _, err := e.extraKeys("run-a", false); err == nil {
		t.Fatal("extraKeys on an unreadable directory returned no error")
	}
}

func TestCommitAllReachesExtrasWhenMainCheckoutIsGone(t *testing.T) {
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws1")
	ctx := t.Context()
	main, _, err := e.CreateRunCheckout(ctx, "ws1", "run-multi", "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	extra, _, err := e.CreateRunCheckout(ctx, "ws1", domain.RepoKey("run-multi", 1), "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(extra, "work.txt"), []byte("unsaved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(main); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CommitAll(ctx, "run-multi", "wip", domain.GitIdentity{}, nil); !errors.Is(err, ErrCheckoutNotFound) {
		t.Fatalf("CommitAll = %v, want ErrCheckoutNotFound", err)
	}
	status, err := exec.Command("git", "-C", extra, "status", "--porcelain").Output()
	if err != nil || len(status) != 0 {
		t.Fatalf("extra after CommitAll: status %q, %v; want committed", status, err)
	}
	if _, err = e.PublishRunBranch(ctx, "run-multi"); !errors.Is(err, ErrCheckoutNotFound) {
		t.Fatalf("PublishRunBranch = %v, want ErrCheckoutNotFound", err)
	}
}

// fetchSetup gives workspace ws1 a branch feature one commit past main, and
// a session checkout to fetch it into. It returns the checkout and the
// branch's commit.
func fetchSetup(t *testing.T, e *Engine) (checkout, commit string) {
	t.Helper()
	seedEvidenceWorkspace(t, e, "ws1")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run-into", "main", "into", "")
	if err != nil {
		t.Fatal(err)
	}
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	return checkout, pushCommit(t, repo, "feature", "feature.txt")
}

// pushCommit commits name onto main of a clone of repo and pushes it as
// branch, returning the commit.
func pushCommit(t *testing.T, repo, branch, name string) string {
	t.Helper()
	work := t.TempDir()
	gitFileTest(t, work, "clone", "-q", "--branch", "main", repo, ".")
	if err := os.WriteFile(filepath.Join(work, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, work, "add", name)
	gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-q", "-m", name)
	gitFileTest(t, work, "push", "-q", "--force", repo, "HEAD:refs/heads/"+branch)
	return runCheckoutGit(t, work, "rev-parse", "HEAD")
}

func TestFetchRunBranchIgnoresTheCheckoutHooks(t *testing.T) {
	e := newUnitEngine(t)
	checkout, want := fetchSetup(t, e)
	marker := filepath.Join(t.TempDir(), "ran")
	script := []byte("#!/bin/sh\nprintf ran >> " + marker + "\n")
	hook := filepath.Join(checkout, ".git", "hooks", "reference-transaction")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, script, 0o755); err != nil {
		t.Fatal(err)
	}
	monitor := filepath.Join(t.TempDir(), "monitor")
	if err := os.WriteFile(monitor, script, 0o755); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "config", "core.fsmonitor", monitor)

	got, err := e.FetchRunBranch(t.Context(), "ws1", "feature", "run-into", "refs/remotes/children/run-other")
	if err != nil {
		t.Fatalf("FetchRunBranch: %v", err)
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Errorf("marker written, stat = %v", statErr)
	}
	if got != want {
		t.Fatalf("FetchRunBranch = %s, want %s", got, want)
	}
	if ref := runCheckoutGit(t, checkout, "-c", "core.hooksPath=/dev/null", "rev-parse", "refs/remotes/children/run-other"); ref != want {
		t.Fatalf("checkout ref = %s, want %s", ref, want)
	}
}

func TestFetchRunBranchIgnoresTheCheckoutURLRewrites(t *testing.T) {
	e := newUnitEngine(t)
	checkout, want := fetchSetup(t, e)
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other.git")
	gitFileTest(t, filepath.Dir(other), "clone", "-q", "--bare", repo, other)
	decoy := pushCommit(t, other, "feature", "decoy.txt")
	runCheckoutGit(t, checkout, "config", "url."+other+".insteadOf", repo)

	got, err := e.FetchRunBranch(t.Context(), "ws1", "feature", "run-into", "refs/remotes/children/run-other")
	if err != nil {
		t.Fatalf("FetchRunBranch: %v", err)
	}
	if got != want {
		t.Fatalf("FetchRunBranch = %s, want %s", got, want)
	}
	if ref := runCheckoutGit(t, checkout, "rev-parse", "refs/remotes/children/run-other"); ref != want {
		t.Fatalf("checkout ref = %s, want %s", ref, want)
	}
	cmd := exec.Command("git", "-C", checkout, "cat-file", "-e", decoy)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if cmd.Run() == nil {
		t.Fatalf("the checkout holds decoy commit %s", decoy)
	}
}

// gitBeforeFetch makes e run the shell command before each git fetch or
// pack-objects, with git on PATH.
func gitBeforeFetch(t *testing.T, e *Engine, command string) {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\n" +
		"case \" $* \" in *\" fetch \"*|*\" pack-objects \"*)\n" +
		"  ( git() { '" + gitBin + "' \"$@\"; }; " + command + " ) || exit 1;;\n" +
		"esac\n" +
		"exec '" + gitBin + "' \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e.cfg.GitPath = wrapper
}

func TestFetchRunBranchFailsWhenTheRefMovesDuringTheFetch(t *testing.T) {
	e := newUnitEngine(t)
	checkout, first := fetchSetup(t, e)
	const ref = "refs/remotes/children/run-other"
	if got, err := e.FetchRunBranch(t.Context(), "ws1", "feature", "run-into", ref); err != nil || got != first {
		t.Fatalf("first FetchRunBranch = %s, %v; want %s", got, err, first)
	}
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	pushCommit(t, repo, "feature", "second.txt")
	base := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	gitBeforeFetch(t, e, "git -C '"+checkout+"' -c core.hooksPath=/dev/null update-ref "+ref+" "+base)

	got, fetchErr := e.FetchRunBranch(t.Context(), "ws1", "feature", "run-into", ref)
	if fetchErr == nil || !strings.Contains(fetchErr.Error(), fmt.Sprintf("expected %q", first)) {
		t.Fatalf("FetchRunBranch = %s, %v; want the ref's expected old value refused", got, fetchErr)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", ref); got != base {
		t.Fatalf("checkout ref = %s, want %s", got, base)
	}
	if _, err := os.Lstat(filepath.Join(checkout, ".git", ref+".lock")); !os.IsNotExist(err) {
		t.Fatalf("lock file stat = %v, want none", err)
	}
}

func TestFetchRunBranchWritesNoReflog(t *testing.T) {
	e := newUnitEngine(t)
	checkout, want := fetchSetup(t, e)
	runCheckoutGit(t, checkout, "config", "core.logAllRefUpdates", "always")
	const ref = "refs/remotes/children/run-other"
	for range 2 {
		if got, err := e.FetchRunBranch(t.Context(), "ws1", "feature", "run-into", ref); err != nil || got != want {
			t.Fatalf("FetchRunBranch = %s, %v; want %s", got, err, want)
		}
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", ref); got != want {
		t.Fatalf("checkout ref = %s, want %s", got, want)
	}
	if _, err := os.Lstat(filepath.Join(checkout, ".git", "logs", ref)); !os.IsNotExist(err) {
		t.Fatalf("reflog stat = %v, want none", err)
	}
}

func TestFetchRunBranchRefusesALinkInTheRefPath(t *testing.T) {
	for _, linked := range []string{"logs/refs/remotes/children", "refs/remotes/children"} {
		t.Run(linked, func(t *testing.T) {
			e := newUnitEngine(t)
			checkout, _ := fetchSetup(t, e)
			runCheckoutGit(t, checkout, "config", "core.logAllRefUpdates", "always")
			outside := t.TempDir()
			link := filepath.Join(checkout, ".git", filepath.FromSlash(linked))
			// The link appears after the fetch has read the ref.
			gitBeforeFetch(t, e, "mkdir -p '"+filepath.Dir(link)+"' && ln -sfn '"+outside+"' '"+link+"'")
			_, _ = e.FetchRunBranch(t.Context(), "ws1", "feature", "run-into", "refs/remotes/children/run-other")
			entries, err := os.ReadDir(outside)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("outside directory holds %d entries, want none", len(entries))
			}
		})
	}
}
