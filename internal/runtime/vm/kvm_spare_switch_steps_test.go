//go:build kvm

package vm

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// TestKVMASparesSwitchAtProductionSize switches spares to a lead session's
// commit as production's claims do, and logs every step of each switch. The
// repository is the size of this one, 6,000 files of 80 MB. The lead forked
// from a commit of the base branch that 300 files have changed since, which
// 25 commits here do, and committed 20 files of its own while the spares
// waited at the base branch's head, in VMs the size production starts.
// CLOUDFIELD_VM_TEST_SWITCH_REPO names a real repository to use instead, as
// <bare repository>:<the lead's fork point>:<the base branch's head>.
// Each VM is killed as soon as its helper has synced the switched checkout
// to disk, which the helper does after the switch, and must come up again
// with the whole switch.
func TestKVMASparesSwitchAtProductionSize(t *testing.T) {
	h := newCheckoutHost(t)
	h.cpus, h.memory = 8, 8880<<20
	const ws = domain.WorkspaceID("ws-switch-steps")
	repo := filepath.Join(h.repos, string(ws)+".git")
	var fork, base string
	if real := strings.Split(os.Getenv("CLOUDFIELD_VM_TEST_SWITCH_REPO"), ":"); len(real) == 3 {
		fork, base = real[1], real[2]
		hostGit(t, h.repos, "clone", "--quiet", "--bare", real[0], repo)
	} else {
		seed := t.TempDir()
		hostGit(t, seed, "init", "--quiet", "--initial-branch=main")
		random := rand.NewChaCha8([32]byte{})
		content := make([]byte, 13<<10)
		file := func(i int) string { return filepath.Join(seed, "src", fmt.Sprint(i%200), fmt.Sprintf("f%d.txt", i)) }
		for i := range 6000 {
			if err := os.MkdirAll(filepath.Dir(file(i)), 0o755); err != nil {
				t.Fatal(err)
			}
			_, _ = random.Read(content)
			if err := os.WriteFile(file(i), fmt.Appendf(nil, "%x\n", content[:len(content)/2]), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		hostGit(t, seed, "add", ".")
		hostGit(t, seed, "commit", "--quiet", "-m", "seed")
		fork = hostGit(t, seed, "rev-parse", "HEAD")
		for i := range 300 {
			appendLine(t, file(i*20), "the base branch changed this")
		}
		hostGit(t, seed, "commit", "--quiet", "-a", "-m", "base moves on")
		base = hostGit(t, seed, "rev-parse", "HEAD")
		hostGit(t, h.repos, "clone", "--quiet", "--bare", seed, repo)
		// A workspace's repository holds most of its objects in packs.
		hostGit(t, repo, "repack", "-a", "-d", "--quiet")
	}
	hostGit(t, repo, "update-ref", "refs/heads/main", base)
	hostGit(t, repo, "symbolic-ref", "HEAD", "refs/heads/main")
	hostGit(t, repo, "config", "receive.autogc", "false")
	files := len(strings.Split(hostGit(t, repo, "ls-tree", "-r", "--name-only", base), "\n"))

	took := map[string][]time.Duration{}
	var names []string
	const rounds = 5
	for round := range rounds {
		key := fmt.Sprintf("run-switch-steps-%d", round)
		run := domain.RunID(key)
		t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
		t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), run) })
		checkout, _, err := h.git.CreateSpareCheckoutAt(t.Context(), ws, run, base, "main", domain.DefaultBranchPrefix, "", true)
		if err != nil {
			t.Fatal(err)
		}
		h.boot(t, key, checkout, "1000:1000")
		if err = h.git.StartDiffWatch(t.Context(), ws, run); err != nil {
			t.Fatal(err)
		}
		// The claim's check reads every file whose stat data the index
		// does not hold, and the disk's index held the server's.
		if stale := h.sh(t, key, `f=$(git ls-files | head -n 1); entry=$(git ls-files --debug -- "$f" | tr -s ' \t' ' ')
echo "$entry" | grep -qx " dev: [0-9]* ino: $(stat -c %i "$f")" && echo "$entry" | grep -qx " uid: $(stat -c '%u gid: %g' "$f")" || echo "$entry"`); stale != "" {
			t.Fatalf("the waiting spare's index holds the server's stat data of a file, not its VM's: %s", stale)
		}
		packs := h.sh(t, key, "ls .git/objects/pack")
		// A spare's agent starts before its vCPUs stop.
		time.Sleep(5 * time.Second)
		if err = h.e.halt(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		leadBranch := fmt.Sprintf("cloudfield/run-lead-%d", round)
		clone := t.TempDir()
		hostGit(t, clone, "clone", "--quiet", "--no-checkout", repo, ".")
		hostGit(t, clone, "checkout", "--quiet", "-b", leadBranch, fork)
		tracked := strings.Split(hostGit(t, clone, "ls-files", "src", "internal"), "\n")
		for i := range 20 {
			appendLine(t, filepath.Join(clone, tracked[i*len(tracked)/20]), fmt.Sprintf("lead %d changed this", round))
		}
		hostGit(t, clone, "commit", "--quiet", "-a", "-m", "the lead's work")
		hostGit(t, clone, "push", "--quiet", "origin", leadBranch)
		lead := hostGit(t, repo, "rev-parse", leadBranch)
		differ := len(strings.Split(hostGit(t, repo, "diff", "--name-only", base, lead), "\n"))
		if err = h.e.unhalt(t.Context(), key); err != nil {
			t.Fatal(err)
		}

		began := time.Now()
		steps, err := h.git.SwitchSpareBase(t.Context(), run, lead, leadBranch)
		if err != nil {
			t.Fatal(err)
		}
		whole := time.Since(began)
		synced := regexp.MustCompile(`synced the switched checkout to disk checkout=` + key + ` took=(\S+)\s`)
		var sync time.Duration
		for {
			console, _ := os.ReadFile(h.e.path(key, consoleLog))
			if m := synced.FindSubmatch(console); m != nil {
				if sync, err = time.ParseDuration(string(m[1])); err != nil {
					t.Fatal(err)
				}
				break
			}
			if time.Since(began) > 30*time.Second {
				t.Fatalf("the helper did not log the switched checkout's sync to disk: %s", console)
			}
			time.Sleep(10 * time.Millisecond)
		}
		// A killed monitor loses what the guest had not written to its disks.
		if err = h.e.end(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		killed := time.Since(began) - whole
		if err = h.e.start(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		steps = append([]guest.Step{{Name: "whole", Took: whole}}, steps...)
		steps = append(steps, guest.Step{Name: "sync_after", Took: sync}, guest.Step{Name: "killed_after", Took: killed})
		var line []string
		for _, s := range steps {
			line = append(line, fmt.Sprintf("%s=%s", s.Name, s.Took.Round(time.Millisecond)))
			if round == 0 {
				names = append(names, s.Name)
			}
			took[s.Name] = append(took[s.Name], s.Took)
		}
		t.Logf("switch %d of %d files to a commit %d differ in: %s", round, files, differ, strings.Join(line, " "))
		if got := h.sh(t, key, "git rev-parse HEAD && git status --porcelain --ignored --untracked-files=all && git fsck --strict --no-dangling"); got != lead {
			t.Fatalf("the switched checkout of the VM that was killed is at %q with those files written or objects damaged, want %s and none", got, lead)
		}
		// git syncs each pack it stores to disk.
		if got := h.sh(t, key, "ls .git/objects/pack"); got != packs {
			t.Errorf("the switch stored the lead's few objects as a pack: the checkout has %q, had %q", got, packs)
		}
		if err = h.e.destroy(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	var line []string
	for _, name := range names {
		slices.Sort(took[name])
		line = append(line, fmt.Sprintf("%s=%s", name, took[name][len(took[name])/2].Round(time.Millisecond)))
	}
	t.Logf("median of %d switches: %s", rounds, strings.Join(line, " "))
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(line + "\n")
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}
