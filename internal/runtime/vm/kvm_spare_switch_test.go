//go:build kvm

package vm

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

// TestKVMASwitchedSpareIsTheSessionAColdStartMakes starts a spare at a
// workspace's base. A lead session's branch, forked before that base, then
// gets a commit, and the test switches the spare's checkout to the lead's
// commit and names its branch, the steps of a claim for a launch from
// another commit than the spare's. A session started cold from the same
// commit is the measure. Both must agree in every file, the index, HEAD,
// the refs, the git config, what .git holds, the recorded fork point and
// base branch, the snapshot store's baseline, and in what their diff watch
// and their live diff report of one same change. In the last case the
// server restarts while the spare waits, and the next server's engine
// switches the spare the last one left.
func TestKVMASwitchedSpareIsTheSessionAColdStartMakes(t *testing.T) {
	h := newCheckoutHost(t)
	checkouts := filepath.Join(os.Getenv("AETHER_VM_TEST_DIR"), "checkouts")
	for _, size := range []struct {
		name           string
		files, changed int
		// own is a lead that committed since it forked, and attributes one
		// whose commit also converts a file neither side changed.
		own, attributes, kept bool
	}{{"small", 50, 5, true, true, false}, {"large", 20000, 5000, true, false, false}, {"behind", 50, 5, false, false, false}, {"kept", 50, 5, true, false, true}} {
		t.Run(size.name, func(t *testing.T) {
			ws := domain.WorkspaceID("ws-switch-" + size.name)
			h.workspace(t, ws, size.files)
			repo := filepath.Join(h.repos, string(ws)+".git")
			// A push's background gc removes loose objects under the clone
			// that fills a prepared disk.
			hostGit(t, repo, "config", "receive.autogc", "false")
			spare, cold := domain.RunID("run-switch-"+size.name+"-s"), domain.RunID("run-switch-"+size.name+"-c")
			for _, key := range []domain.RunID{spare, cold} {
				t.Cleanup(func() { _ = h.e.destroy(context.Background(), string(key)) })
				t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), key) })
			}
			clone := t.TempDir()
			hostGit(t, clone, "clone", "--quiet", repo, ".")
			write := func(name, content string) {
				t.Helper()
				path := filepath.Join(clone, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			file := func(i int) string { return filepath.Join("src", strconv.Itoa(i%200), fmt.Sprintf("f%d.txt", i)) }
			// The base branch moves on from where the lead forked: files only
			// it has, files it changed, a file it deleted.
			hostGit(t, clone, "branch", "lead")
			for i := range size.changed {
				write(file(size.files-1-i), "the base branch changed this\n")
			}
			write("base-only/deep/file.txt", "only on the base branch\n")
			hostGit(t, clone, "rm", "--quiet", file(size.changed))
			hostGit(t, clone, "add", ".")
			hostGit(t, clone, "commit", "--quiet", "-m", "base moves on")
			hostGit(t, clone, "push", "--quiet", "origin", "main")
			base := hostGit(t, repo, "rev-parse", "main")

			checkout, made, err := h.git.CreateSpareCheckoutAt(t.Context(), ws, spare, base, "main", "")
			if err != nil {
				t.Fatal(err)
			}
			h.boot(t, string(spare), checkout, "1000:1000")
			if err = h.git.StartDiffWatch(t.Context(), ws, spare); err != nil {
				t.Fatal(err)
			}

			if size.kept {
				if err = h.git.Close(); err != nil {
					t.Fatal(err)
				}
				if h.git, err = h.newGit(); err != nil {
					t.Fatal(err)
				}
				// As the claim of a spare the last server left does.
				if err = h.git.StartDiffWatch(t.Context(), ws, spare); err != nil {
					t.Fatal(err)
				}
			}

			// The lead commits after the spare started: changed and new
			// files, a mode and a symlink.
			const leadBranch = "cloudfield/run-lead"
			hostGit(t, clone, "checkout", "--quiet", "-b", leadBranch, "lead")
			if size.own {
				for i := range size.changed {
					write(file(i), "the lead changed this\n")
				}
				write("lead/new.txt", "only on the lead's branch\n")
				write("lead/run.sh", "#!/bin/sh\n")
				if err = os.Chmod(filepath.Join(clone, "lead/run.sh"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err = os.Symlink("new.txt", filepath.Join(clone, "lead/link")); err != nil {
					t.Fatal(err)
				}
				if size.attributes {
					write(".gitattributes", "f"+strconv.Itoa(size.files/2)+".txt text eol=crlf\n")
				}
				hostGit(t, clone, "add", ".")
				hostGit(t, clone, "commit", "--quiet", "-m", "the lead's work")
			}
			hostGit(t, clone, "push", "--quiet", "origin", leadBranch)
			lead := hostGit(t, repo, "rev-parse", leadBranch)
			differ := len(strings.Split(hostGit(t, repo, "diff", "--name-only", base, lead), "\n"))

			coldCheckout, coldBranch, err := h.git.CreateRunCheckoutAt(t.Context(), ws, cold, lead, leadBranch, "a task", "")
			if err != nil {
				t.Fatal(err)
			}
			h.boot(t, string(cold), coldCheckout, "1000:1000")
			if err = h.git.StartDiffWatch(t.Context(), ws, cold); err != nil {
				t.Fatal(err)
			}

			began := time.Now()
			if err = h.git.SwitchSpareBase(t.Context(), spare, lead, leadBranch); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: switched a checkout of %d files to a commit %d files differ in, in %s", size.name, size.files, differ, time.Since(began).Round(time.Millisecond))
			branch, err := h.git.NameRunBranch(t.Context(), spare, "a task")
			if err != nil {
				t.Fatal(err)
			}
			h.sh(t, string(spare), "git branch -m "+made+" "+branch)

			// What a session can see of its checkout. The branch carries the
			// session's own ID, so it is taken out of what is compared.
			guest := func(key domain.RunID, own string) map[string]string {
				t.Helper()
				out := h.sh(t, string(key), `set -e
export LC_ALL=C
echo "head=$(git rev-parse HEAD)"
echo "branch=$(git symbolic-ref --short HEAD)"
echo "base branch at=$(git rev-parse refs/remotes/origin/`+leadBranch+`)"
echo "written=$(git status --porcelain --ignored --untracked-files=all | sha256sum)"
echo "index=$(git ls-files -s | sha256sum)"
echo "paths=$(find . -path ./.git -prune -o -printf '%P %y %m %l\n' | sort | sha256sum)"
echo "content=$(find . -path ./.git -prune -o -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum)"
echo "converted=$(od -c src/*/f`+strconv.Itoa(size.files/2)+`.txt | sha256sum)"
echo "refs=$(git for-each-ref --format='%(refname) %(objectname)' | grep -v -F -e /`+own+`' ' -e /`+made+`' ' | sha256sum)"
echo "config=$(git config --local --list | grep -v '^aether.branch=' | sort | sha256sum)"
echo "git dir=$(ls -A .git | sort | tr '\n' ' ')"
echo "hooks=$(ls -A .git/hooks | sort | sha256sum)"
echo "fork point=$(git config aether.base)"`)
				state := map[string]string{}
				for line := range strings.SplitSeq(out, "\n") {
					name, value, _ := strings.Cut(line, "=")
					state[name] = value
				}
				return state
			}
			// What the server recorded of it.
			host := func(key domain.RunID, own string) map[string]string {
				t.Helper()
				data, readErr := os.ReadFile(filepath.Join(checkouts, string(key)+".json"))
				if readErr != nil {
					t.Fatal(readErr)
				}
				var meta map[string]any
				if readErr = json.Unmarshal(data, &meta); readErr != nil {
					t.Fatal(readErr)
				}
				state := map[string]string{
					"published branch": hostGit(t, repo, "rev-parse", "refs/heads/"+own),
					"store baseline":   hostGit(t, filepath.Join(checkouts, string(key)+".diffsnap"), "rev-parse", "refs/aether/base"),
				}
				for _, field := range []string{"base", "base_branch", "workspace", "vm", "target", "spare"} {
					state["recorded "+field] = fmt.Sprint(meta[field])
				}
				return state
			}
			want, got := guest(cold, coldBranch), guest(spare, branch)
			maps.Copy(want, host(cold, coldBranch))
			maps.Copy(got, host(spare, branch))
			want["branch"], got["branch"] = strings.TrimPrefix(want["branch"], coldBranch), strings.TrimPrefix(got["branch"], branch)
			if want["head"] != lead || want["fork point"] != lead || want["recorded base_branch"] != leadBranch {
				t.Fatalf("the cold session is at %+v, want it from %s on %s", want, lead, leadBranch)
			}
			for name, value := range want {
				if got[name] != value {
					t.Errorf("%s: the switched spare has %q, the cold session %q", name, got[name], value)
				}
			}
			if len(got) != len(want) {
				t.Errorf("the switched spare reports %d fields, the cold session %d", len(got), len(want))
			}

			// One same change in both: the diff watch and the live diff
			// count it from the lead's commit, over the same trees.
			for _, key := range []domain.RunID{cold, spare} {
				h.sh(t, string(key), "echo mine > mine.txt")
			}
			diffs := map[domain.RunID]events.RunDiffPayload{}
			for timeout := time.After(2 * time.Minute); len(diffs) < 2; {
				select {
				case ev := <-h.diffs:
					p := ev.Payload.(events.RunDiffPayload)
					if len(p.Files) == 1 && p.Files[0].Path == "mine.txt" && p.Tree != "" {
						diffs[ev.RunID] = p
					}
				case <-timeout:
					t.Fatalf("no run.diff with mine.txt alone from both sessions: %+v", diffs)
				}
			}
			if c, s := diffs[cold], diffs[spare]; c.Base != lead || s.Base != c.Base || s.Head != c.Head || s.Tree != c.Tree || s.ParentTree != c.ParentTree || s.HistoryGap != c.HistoryGap {
				t.Errorf("the switched spare's diff watch reported %+v, the cold session's %+v", s, c)
			}
			patch := func(key domain.RunID) gitengine.Patch {
				t.Helper()
				p, patchErr := h.git.RunPatch(t.Context(), key, gitengine.PatchRequest{})
				if patchErr != nil {
					t.Fatal(patchErr)
				}
				return p
			}
			if c, s := patch(cold), patch(spare); s != c || !strings.Contains(c.Text, "mine.txt") {
				t.Errorf("the switched spare's live diff is %+v, the cold session's %+v", s, c)
			}
		})
	}
}
