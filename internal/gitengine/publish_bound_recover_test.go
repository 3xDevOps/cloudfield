package gitengine

import (
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A publish that moved the branch but stopped before it recorded the tip,
// as at a server crash, still lets cleanup publish an amend of that tip
// once the bound is raised: the session published it itself.
func TestCleanupPublishesAnAmendOfATipWhoseRecordWasCutShort(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "amend", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	first := commitRandom(t, checkout, "small.bin", 100)
	// git cannot write the record while a ref sits below its name.
	blocker := filepath.Join(store, filepath.FromSlash(publishedTipRef))
	if err = os.MkdirAll(blocker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(blocker, "blocked"), []byte(first+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.PublishRunBranch(ctx, "run1"); err == nil {
		t.Fatal("PublishRunBranch with its record blocked = nil, want the record's failure")
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != first {
		t.Fatalf("%s = %s, want the publish's move to %s", branch, tip, first)
	}
	if err = os.RemoveAll(blocker); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err = os.WriteFile(filepath.Join(checkout, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "big.bin")
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "--amend", "--no-edit")...)
	amend := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch of the amend = %v, want a refusal", err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout once the bound is raised: %v", err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != amend {
		t.Fatalf("%s = %s after cleanup, want the amend %s", branch, tip, amend)
	}
}

// A watch that starts while its branch cannot be read does not move the
// branch back from a member's push past the HEAD: it reads the branch again
// before it publishes.
func TestAWatchThatCannotReadItsBranchKeepsAMembersPush(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "member", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "small.bin", 100)
	if got, pubErr := e.PublishRunBranch(ctx, "run1"); pubErr != nil || got != head {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, pubErr, head)
	}
	ref := "refs/heads/" + branch
	member := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "a member's push", ref+"^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", ref, member)
	dir := t.TempDir()
	fail, reads := filepath.Join(dir, "fail"), filepath.Join(dir, "reads")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" rev-parse --verify --quiet " + ref + " \"*) echo >> '" + reads + "'; if [ -f '" + fail + "' ]; then mv '" + fail + "' '" + fail + ".done'; echo 'fatal: cannot read the branch' >&2; exit 128; fi ;; esac\nexec '" + realGit + "' \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(fail, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.GitPath = wrapper
	restarted, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if err = restarted.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(fail + ".done"); statErr != nil {
		t.Fatalf("the watch never read its branch through the failing read: %v", statErr)
	}
	waitFor(t, func() bool {
		data, _ := os.ReadFile(reads)
		return strings.Count(string(data), "\n") >= 2
	})
	restarted.StopDiffWatch("run1")
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != member {
		t.Fatalf("%s = %s, want the member's push %s", branch, tip, member)
	}
}

// Publishing an ended session's kept main checkout, as a parent's fetch of
// its ended subsession does, is not held up by an extra repository whose
// commits are over its own workspace's bound: the fetch copies the main
// branch alone.
func TestPublishKeptBranchLeavesTheExtrasOut(t *testing.T) {
	e, _, _ := boundEngine(t)
	ctx := t.Context()
	extraRepo, err := e.InitWorkspaceRepo(ctx, "ws2")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws2")
	main, branch, err := e.CreateRunCheckout(ctx, "ws1", "run-multi", "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	extra, _, err := e.CreateRunCheckout(ctx, "ws2", domain.RepoKey("run-multi", 1), "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, extraRepo, "config", boundKey, "20000")
	head := commitRandom(t, main, "small.bin", 100)
	commitRandom(t, extra, "big.bin", 100_000)
	if _, err = e.PublishRunBranch(ctx, "run-multi"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want the extra repository's refusal", err)
	}
	if err = e.PublishKeptBranch(ctx, "run-multi"); err != nil {
		t.Fatalf("publishing the kept main checkout = %v, want nil beside the extra's refusal", err)
	}
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s, want %s", branch, tip, head)
	}
}

// Cleanup moves a branch a member pushed to only when the session's HEAD is
// a fast-forward of it in the workspace repository: what the checkout's
// object directory says of the two commits does not decide it.
func TestCleanupChecksTheFastForwardInTheWorkspaceRepository(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "fast-forward", "")
	if err != nil {
		t.Fatal(err)
	}
	first := commitRandom(t, checkout, "small.bin", 100)
	if got, pubErr := e.PublishRunBranch(ctx, "run1"); pubErr != nil || got != first {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, pubErr, first)
	}
	ref := "refs/heads/" + branch
	member := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "a member's push", ref+"^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", ref, member)
	next := commitRandom(t, checkout, "next.bin", 100)
	head := commitRandom(t, checkout, "last.bin", 100)
	runCheckoutGit(t, checkout, "fetch", "--quiet", repo, ref)
	writeParents(t, checkout, member, next)
	if _, err = exec.Command("git", "-C", checkout, "merge-base", "--is-ancestor", member, head).Output(); err != nil {
		t.Fatalf("the checkout's object directory does not give %s %s as an ancestor: %v", head, member, err)
	}
	if err = e.RemoveRunCheckout(ctx, "run1"); err == nil {
		t.Fatal("RemoveRunCheckout = nil, want the checkout kept beside the member's push")
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != member {
		t.Fatalf("%s = %s after cleanup, want the member's push %s", branch, tip, member)
	}
}

// writeParents writes into checkout's object directory a record that gives
// child parent as its only parent.
func writeParents(t *testing.T, checkout, parent, child string) {
	t.Helper()
	type entry struct {
		oid, tree []byte
		parent    uint32
		gen       uint32
		date      uint64
	}
	var entries []entry
	for i, id := range []string{parent, child} {
		fields := strings.Fields(runCheckoutGit(t, checkout, "show", "-s", "--format=%T %ct", id))
		date, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		oid, _ := hex.DecodeString(id)
		tree, _ := hex.DecodeString(fields[0])
		entries = append(entries, entry{oid: oid, tree: tree, parent: 0x70000000, gen: uint32(i + 1), date: date})
	}
	if bytes.Compare(entries[0].oid, entries[1].oid) > 0 {
		entries[0], entries[1] = entries[1], entries[0]
	}
	for i := range entries {
		if hex.EncodeToString(entries[i].oid) == child {
			entries[i].parent = uint32(1 - i)
		}
	}
	var fanout, oids, data bytes.Buffer
	for b := range 256 {
		n := 0
		for _, en := range entries {
			if int(en.oid[0]) <= b {
				n++
			}
		}
		_ = binary.Write(&fanout, binary.BigEndian, uint32(n))
	}
	for _, en := range entries {
		oids.Write(en.oid)
		data.Write(en.tree)
		_ = binary.Write(&data, binary.BigEndian, en.parent)
		_ = binary.Write(&data, binary.BigEndian, uint32(0x70000000))
		_ = binary.Write(&data, binary.BigEndian, en.gen<<2|uint32(en.date>>32)&3)
		_ = binary.Write(&data, binary.BigEndian, uint32(en.date))
	}
	var file bytes.Buffer
	file.WriteString("CGPH")
	file.Write([]byte{1, 1, 3, 0})
	offset := uint64(8 + 4*12)
	for _, chunk := range []struct {
		id   string
		size int
	}{{"OIDF", fanout.Len()}, {"OIDL", oids.Len()}, {"CDAT", data.Len()}, {"\x00\x00\x00\x00", 0}} {
		file.WriteString(chunk.id)
		_ = binary.Write(&file, binary.BigEndian, offset)
		offset += uint64(chunk.size)
	}
	file.Write(fanout.Bytes())
	file.Write(oids.Bytes())
	file.Write(data.Bytes())
	sum := sha1.Sum(file.Bytes())
	file.Write(sum[:])
	info := filepath.Join(checkout, ".git", "objects", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(info, "commit-graph"), file.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A publish whose indexing runs past its bound fails, and cleanup keeps the
// checkout: no index-pack, nor any process it started, is left running.
func TestABoundOnTheTimeAPublishSpendsIndexing(t *testing.T) {
	dir := t.TempDir()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	marker := strconv.Itoa(20 + os.Getpid()%10)
	pack := filepath.Join(dir, "pack")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" index-pack \"*) cat > '" + pack + "'; sleep " + marker + ".25; exec '" + realGit + "' \"$@\" < '" + pack + "' ;; esac\nexec '" + realGit + "' \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	e.publishIndexing = time.Second
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "indexing", "")
	if err != nil {
		t.Fatal(err)
	}
	before := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch)
	commitRandom(t, checkout, "small.bin", 100)
	if err = e.RemoveRunCheckout(ctx, "run1"); err == nil {
		t.Fatal("RemoveRunCheckout = nil, want the checkout kept once indexing ran past its bound")
	}
	if _, statErr := os.Stat(checkout); statErr != nil {
		t.Fatalf("the checkout is gone: %v", statErr)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != before {
		t.Fatalf("%s moved to %s", branch, tip)
	}
	if out, _ := exec.Command("pgrep", "-f", "sleep "+marker+".25").Output(); len(out) != 0 {
		t.Fatalf("processes the publish's indexing started are left running: %s", out)
	}
}

// Two publishes of one session at once never index a pack at the same
// time: the second waits for the first.
func TestOnePublishAtATimePerSession(t *testing.T) {
	dir := t.TempDir()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	busy, overlaps := filepath.Join(dir, "busy"), filepath.Join(dir, "overlaps")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" index-pack \"*) if ! mkdir '" + busy + "' 2>/dev/null; then echo >> '" + overlaps + "'; fi; sleep 0.5; '" + realGit + "' \"$@\"; rc=$?; rmdir '" + busy + "' 2>/dev/null; exit $rc ;; esac\nexec '" + realGit + "' \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, _ := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "twice", "")
	if err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "small.bin", 100)
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, pubErr := e.PublishRunBranch(ctx, "run1")
			done <- pubErr
		}()
	}
	for range 2 {
		if err = <-done; err != nil {
			t.Fatalf("PublishRunBranch: %v", err)
		}
	}
	if _, statErr := os.Stat(overlaps); statErr == nil {
		t.Fatal("two publishes of one session indexed a pack at the same time")
	}
}

// A diff watch whose publish was refused does not publish a reset back to
// the HEAD it published over a member's push past that HEAD made since.
func TestAWatchKeepsAMembersPushWhenARefusedHeadIsReset(t *testing.T) {
	e, told, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "reset", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + branch
	first := commitRandom(t, checkout, "small.bin", 100)
	waitFor(t, func() bool { return runCheckoutGit(t, repo, "rev-parse", ref) == first })
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	commitRandom(t, checkout, "big.bin", 100_000)
	waitFor(t, func() bool { return told.tries() > 0 })
	member := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "a member's push", ref+"^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", ref, member)
	runCheckoutGit(t, checkout, "reset", "--quiet", "--hard", first)
	e.StopDiffWatch("run1")
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != member {
		t.Fatalf("%s = %s after the reset, want the member's push %s", branch, tip, member)
	}
}

// Cleanup of a stopped VM keeps the checkout when the branch it checked is
// deleted before the publish of what the VM staged: the publish moves the
// branch only from the tip cleanup checked.
func TestAStoppedVMsCleanupKeepsTheCheckoutOfABranchDeletedMeanwhile(t *testing.T) {
	dir := t.TempDir()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	armed, reads := filepath.Join(dir, "armed"), filepath.Join(dir, "reads")
	wrapper := filepath.Join(dir, "git")
	if err = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec '"+realGit+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "deleted", "")
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + branch
	script := "#!/bin/sh\nif [ -f '" + armed + "' ]; then case \" $* \" in *\" -C " + repo + " \"*\" rev-parse --verify --quiet " + ref + " \"*) echo >> '" + reads + "'; if [ \"$(wc -l < '" + reads + "')\" -eq 2 ]; then '" + realGit + "' -C '" + repo + "' update-ref -d " + ref + "; fi ;; esac; fi\nexec '" + realGit + "' \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	commitRandom(t, checkout, "big.bin", 100_000)
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want a refusal", err)
	}
	meta, err := e.readRunMeta("run1")
	if err != nil {
		t.Fatal(err)
	}
	meta.VM = true
	if err = e.writeRunMeta("run1", meta); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = os.WriteFile(armed, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = e.PublishKeptBranch(ctx, "run1"); err == nil {
		t.Fatal("PublishKeptBranch after the branch was deleted = nil, want the checkout kept")
	}
	if got, _ := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", ref).Output(); len(got) != 0 {
		t.Fatalf("cleanup brought back the deleted %s at %s", branch, got)
	}
}

// A VM's import packs no more than the share of the disk it holds: an
// object the store keeps as a delta on a base the repository gained since
// is packed whole, past what the import first sized, and the import then
// holds more before it writes it.
func TestAVMImportPacksNoMoreThanItHolds(t *testing.T) {
	dir := t.TempDir()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	started, release, args := filepath.Join(dir, "started"), filepath.Join(dir, "release"), filepath.Join(dir, "args")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" index-pack \"*) if [ ! -f '" + started + "' ]; then echo \"$*\" > '" + args + "'; touch '" + started + "'; while [ ! -f '" + release + "' ]; do sleep 0.05; done; fi ;; esac\nexec '" + realGit + "' \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "import", "")
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 3<<20)
	_, _ = rand.Read(data)
	for i, size := range []int{len(data), len(data) - 1000} {
		if err = os.WriteFile(filepath.Join(checkout, "data.bin"), data[:size], 0o644); err != nil {
			t.Fatal(err)
		}
		runCheckoutGit(t, checkout, "add", "data.bin")
		runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "-m", "data "+strconv.Itoa(i))...)
	}
	runCheckoutGit(t, checkout, "repack", "-a", "-d", "-f", "-q")
	runCheckoutGit(t, checkout, "push", "--quiet", repo, "HEAD~1:refs/heads/base-only")
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	have := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch)
	meta, err := e.readRunMeta("run1")
	if err != nil {
		t.Fatal(err)
	}
	imported := make(chan error, 1)
	go func() {
		_, importErr := e.importVMHead(ctx, "run1", meta, repo, filepath.Join(checkout, ".git"), head, have, defaultPublishBound)
		imported <- importErr
	}()
	waitFor(t, func() bool { _, statErr := os.Stat(started); return statErr == nil })
	e.vmReceiveMu.Lock()
	reserved := e.vmReceiveReserved
	e.vmReceiveMu.Unlock()
	line, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = <-imported; err != nil {
		t.Fatalf("importVMHead: %v", err)
	}
	_, after, _ := strings.Cut(string(line), "--max-input-size=")
	limit, err := strconv.ParseInt(strings.Fields(after)[0], 10, 64)
	if err != nil || limit > reserved {
		t.Fatalf("the import's index-pack took %q while the import held %d bytes of the free disk, want no more", line, reserved)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s, want %s", branch, tip, head)
	}
}
