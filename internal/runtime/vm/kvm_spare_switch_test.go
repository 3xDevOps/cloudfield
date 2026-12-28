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

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
)

// TestKVMASwitchedSpareIsTheSessionAColdStartMakes starts a spare at a
// workspace's base. A lead session's branch, forked before that base, then
// gets a commit, and the test switches the spare's checkout to the lead's
// commit and names its branch, the steps of a claim for a launch from
// another commit than the spare's. A session started cold from the same
// commit is the measure. Both must agree in every file, the index, HEAD,
// the refs, the git config, what .git holds, the recorded fork point and
// base branch, the snapshot store's baseline, and in what their diff watch
// and their live diff report of one same change. Both VMs are then stopped
// and started, as a relaunch of a closed session or a wake after the host
// rebooted starts them, and must agree again, also in what the guest and
// the VM's record hold of the fork point, in the diff of a second change
// and in the commit and the evidence taken of them. In the last case the
// server restarts while the spare waits, and the next server's engine
// switches the spare the last one left.
func TestKVMASwitchedSpareIsTheSessionAColdStartMakes(t *testing.T) {
	h := newCheckoutHost(t)
	checkouts := filepath.Join(os.Getenv("CLOUDFIELD_VM_TEST_DIR"), "checkouts")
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

			checkout, made, err := h.git.CreateSpareCheckoutAt(t.Context(), ws, spare, base, "main", domain.DefaultBranchPrefix, "", true)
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

			coldCheckout, coldBranch, err := h.git.CreateRunCheckoutAt(t.Context(), ws, cold, lead, leadBranch, domain.DefaultBranchPrefix, "a task", "", true)
			if err != nil {
				t.Fatal(err)
			}
			h.boot(t, string(cold), coldCheckout, "1000:1000")
			if err = h.git.StartDiffWatch(t.Context(), ws, cold); err != nil {
				t.Fatal(err)
			}

			began := time.Now()
			if _, err = h.git.SwitchSpareBase(t.Context(), spare, lead, leadBranch); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: switched a checkout of %d files to a commit %d files differ in, in %s", size.name, size.files, differ, time.Since(began).Round(time.Millisecond))
			branch, err := h.git.NameRunBranch(t.Context(), spare, domain.DefaultBranchPrefix, "a task", "")
			if err != nil {
				t.Fatal(err)
			}
			h.sh(t, string(spare), "git branch -m "+made+" "+branch)

			root := func(key domain.RunID, script string) string {
				t.Helper()
				guestHelper, rootErr := h.e.helper(string(key))
				if rootErr != nil {
					t.Fatal(rootErr)
				}
				rec, rootErr := h.e.load(string(key))
				if rootErr != nil {
					t.Fatal(rootErr)
				}
				code, out, rootErr := h.e.runAsRoot(t.Context(), guestHelper, rec, []string{"/bin/sh", "-c", script})
				if rootErr != nil || code != 0 {
					t.Fatalf("%s: %d %v: %s", script, code, rootErr, out)
				}
				return strings.TrimSpace(out)
			}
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
echo "config=$(git config --local --list | grep -v '^cloudfield.branch=' | sort | sha256sum)"
echo "git dir=$(ls -A .git | sort | tr '\n' ' ')"
echo "hooks=$(ls -A .git/hooks | sort | sha256sum)"
echo "fork point=$(git config cloudfield.base)"`)
				state := map[string]string{}
				for line := range strings.SplitSeq(out, "\n") {
					name, value, _ := strings.Cut(line, "=")
					state[name] = value
				}
				// What the VM's git service recorded, which its diffs count
				// from, and what the VM's record hands it at the next boot.
				var service struct {
					Base       string `json:"base"`
					BaseBranch string `json:"base_branch"`
					Workspace  string `json:"workspace"`
				}
				if jsonErr := json.Unmarshal([]byte(root(key, "cat /run/cloudfield-guest/data/git/"+string(key)+".json")), &service); jsonErr != nil {
					t.Fatal(jsonErr)
				}
				state["guest recorded"] = fmt.Sprint(service)
				state["guest store baseline"] = root(key, "git -C /run/cloudfield-guest/data/git/"+string(key)+".diffsnap for-each-ref --format='%(objectname)' refs/cloudfield/base")
				rec, loadErr := h.e.load(string(key))
				if loadErr != nil {
					t.Fatal(loadErr)
				}
				id := rec.CheckoutDisks[0].Checkout
				state["VM record"] = fmt.Sprint(id.Base, id.BaseBranch, id.Workspace, id.UID, id.GID)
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
				store := filepath.Join(checkouts, string(key)+".diffsnap")
				state := map[string]string{
					"published branch": hostGit(t, repo, "rev-parse", "refs/heads/"+own),
					"store baseline":   hostGit(t, store, "rev-parse", "refs/cloudfield/base"),
					// The pin of the fork point's tree, and no ref of a spare.
					"pin and spare ref": hostGit(t, repo, "for-each-ref", "--format=%(objectname)", "refs/cloudfield/sessions/"+string(key), "refs/cloudfield/spare/"+string(key)),
				}
				for _, field := range []string{"base", "base_branch", "workspace", "vm", "target", "spare"} {
					state["recorded "+field] = fmt.Sprint(meta[field])
				}
				return state
			}
			same := func(when string, later ...string) {
				t.Helper()
				want, got := guest(cold, coldBranch), guest(spare, branch)
				maps.Copy(want, host(cold, coldBranch))
				maps.Copy(got, host(spare, branch))
				for _, name := range later {
					delete(want, name)
					delete(got, name)
				}
				want["branch"], got["branch"] = strings.TrimPrefix(want["branch"], coldBranch), strings.TrimPrefix(got["branch"], branch)
				if want["head"] != lead || want["fork point"] != lead || want["recorded base_branch"] != leadBranch {
					t.Fatalf("%s: the cold session is at %+v, want it from %s on %s", when, want, lead, leadBranch)
				}
				for name, value := range want {
					if got[name] != value {
						t.Errorf("%s: %s: the switched spare has %q, the cold session %q", when, name, got[name], value)
					}
				}
				if len(got) != len(want) {
					t.Errorf("%s: the switched spare reports %d fields, the cold session %d", when, len(got), len(want))
				}
				if t.Failed() {
					t.FailNow()
				}
			}
			patch := func(key domain.RunID) gitengine.Patch {
				t.Helper()
				p, patchErr := h.git.RunPatch(t.Context(), key, gitengine.PatchRequest{})
				if patchErr != nil {
					t.Fatal(patchErr)
				}
				return p
			}
			// One same change in both: the diff watch and the live diff
			// count it from the lead's commit, over the same trees.
			change := func(when, name string, files int) {
				t.Helper()
				for _, key := range []domain.RunID{cold, spare} {
					h.sh(t, string(key), "echo mine > "+name)
				}
				diffs := map[domain.RunID]events.RunDiffPayload{}
				for timeout := time.After(2 * time.Minute); len(diffs) < 2; {
					select {
					case ev := <-h.diffs:
						p := ev.Payload.(events.RunDiffPayload)
						if len(p.Files) == files && p.Files[files-1].Path == name && p.Tree != "" {
							diffs[ev.RunID] = p
						}
					case <-timeout:
						t.Fatalf("%s: no run.diff with %s from both sessions: %+v", when, name, diffs)
					}
				}
				if c, s := diffs[cold], diffs[spare]; c.Base != lead || s.Base != c.Base || s.Head != c.Head || s.Tree != c.Tree || s.ParentTree != c.ParentTree || s.HistoryGap != c.HistoryGap {
					t.Errorf("%s: the switched spare's diff watch reported %+v, the cold session's %+v", when, s, c)
				}
				if c, s := patch(cold), patch(spare); s != c || !strings.Contains(c.Text, name) {
					t.Errorf("%s: the switched spare's live diff is %+v, the cold session's %+v", when, s, c)
				}
				// The store records a snapshot after its event is out.
				recorded := func(key domain.RunID) string {
					return hostGit(t, filepath.Join(checkouts, string(key)+".diffsnap"), "for-each-ref", "--format=%(refname) %(objectname)", "refs/cloudfield/upstream", "refs/cloudfield/published")
				}
				for deadline := time.Now().Add(30 * time.Second); recorded(spare) != recorded(cold) || !strings.Contains(recorded(cold), "refs/cloudfield/published "+diffs[cold].Tree); time.Sleep(200 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("%s: the switched spare's store recorded %q, the cold session's %q, want both at tree %s", when, recorded(spare), recorded(cold), diffs[cold].Tree)
					}
				}
			}
			// Only a boot reads the VM's record, and asks the server again.
			// The VM's store has a baseline from its first snapshot on.
			same("after the claim", "VM record", "guest store baseline")
			change("after the claim", "mine.txt", 1)
			same("after the first change", "VM record")

			// Every boot hands the guest its checkouts' identities again:
			// the one a server restart runs in a VM that is up, then a
			// stop and a start.
			for _, key := range []domain.RunID{cold, spare} {
				if err = h.e.start(t.Context(), string(key)); err != nil {
					t.Fatal(err)
				}
			}
			same("after a start of the running VM")
			for _, key := range []domain.RunID{cold, spare} {
				if err = h.e.stop(t.Context(), string(key), time.Second); err != nil {
					t.Fatal(err)
				}
				h.git.StopDiffWatch(key)
				if err = h.e.start(t.Context(), string(key)); err != nil {
					t.Fatal(err)
				}
				if err = h.git.StartDiffWatch(t.Context(), ws, key); err != nil {
					t.Fatal(err)
				}
			}
			same("after a stop and a start")
			change("after a stop and a start", "mine2.txt", 2)
			same("after the second change")

			// The session's end: the last snapshot, the commit, publication
			// and evidence.
			member := domain.GitIdentity{Name: "Member", Email: "member@localhost"}
			ended := map[domain.RunID]string{}
			for key, own := range map[domain.RunID]string{cold: coldBranch, spare: branch} {
				if err = h.e.stop(t.Context(), string(key), time.Second); err != nil {
					t.Fatal(err)
				}
				h.git.StopDiffWatch(key)
				commit, endErr := h.git.CommitAll(t.Context(), key, "cloudfield: a task", member, nil)
				if endErr != nil {
					t.Fatal(endErr)
				}
				if _, endErr = h.git.PublishRunBranch(t.Context(), key); endErr != nil {
					t.Fatal(endErr)
				}
				revision, endErr := h.git.CaptureEvidence(t.Context(), key, "packet-"+string(key))
				if endErr != nil {
					t.Fatal(endErr)
				}
				ended[key] = fmt.Sprint(hostGit(t, repo, "log", "-1", "--format=%P %T", commit), " published ", hostGit(t, repo, "log", "-1", "--format=%P %T", "refs/heads/"+own),
					" evidence ", revision.BaseCommit, revision.Tree, revision.ChangedFiles, revision.ChangedFilesTruncated)
			}
			if ended[spare] != ended[cold] || !strings.HasPrefix(ended[cold], lead+" ") {
				t.Errorf("the switched spare ended as %s, the cold session as %s, want both on %s", ended[spare], ended[cold], lead)
			}
		})
	}
}
