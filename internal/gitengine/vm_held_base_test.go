package gitengine

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// packingGuest is a VM git service older than Counted whose Objects packs
// from checkout what the wants reach and the haves do not, as the guest's
// does.
type packingGuest struct {
	guestpb.UnimplementedGitServer
	checkout string
}

func (g packingGuest) Head(context.Context, *guestpb.HeadRequest) (*guestpb.HeadReply, error) {
	out, err := exec.Command("git", "-C", g.checkout, "rev-parse", "HEAD").Output()
	if err != nil {
		return nil, err
	}
	return &guestpb.HeadReply{Commit: strings.TrimSpace(string(out))}, nil
}

// Stage stages nothing: it reports the checkout's HEAD and its tree.
func (g packingGuest) Stage(context.Context, *guestpb.StageRequest) (*guestpb.StageReply, error) {
	out, err := exec.Command("git", "-C", g.checkout, "rev-parse", "HEAD^{tree}", "HEAD").Output()
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	return &guestpb.StageReply{Tree: ids[0], Head: ids[1]}, nil
}

func (g packingGuest) Objects(req *guestpb.ObjectsRequest, stream grpc.ServerStreamingServer[guestpb.Chunk]) error {
	if req.GetKey() != string(baseRun) {
		return fmt.Errorf("objects requested from %q, want %q", req.GetKey(), baseRun)
	}
	var revs strings.Builder
	for _, id := range req.GetWants() {
		revs.WriteString(id + "\n")
	}
	for _, id := range req.GetHaves() {
		revs.WriteString("^" + id + "\n")
	}
	cmd := exec.Command("git", "-C", g.checkout, "pack-objects", "--revs", "--stdout", "--quiet")
	cmd.Stdin = strings.NewReader(revs.String())
	pack, err := cmd.Output()
	if err != nil {
		return err
	}
	return stream.Send(&guestpb.Chunk{Data: pack})
}

// vsockListener answers the hybrid vsock CONNECT line as the VM's device does.
type vsockListener struct{ net.Listener }

func (l vsockListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	b := make([]byte, 1)
	for b[0] != '\n' {
		if _, err = io.ReadFull(conn, b); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	if _, err = fmt.Fprintf(conn, "OK 1\n"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// baseReceive is an engine whose workspace ws has main at base, which
// removed x.bin from its parent, and a session ses1 in a VM forked from base
// whose checkout went back to that parent and committed on it, so its tree
// has x.bin again. receive copies the checkout's HEAD and tree into the
// session's store as a reported snapshot.
type baseReceive struct {
	e        *Engine
	repo     string
	checkout string
	base     string
	meta     runMeta
}

const baseRun domain.RunID = "ses1"

func newBaseReceive(t *testing.T) *baseReceive {
	t.Helper()
	return newBaseReceiveServing(t, func(checkout string) guestpb.GitServer { return packingGuest{checkout: checkout} })
}

// newBaseReceiveServing is newBaseReceive with the VM's git service the one
// serve returns for the checkout.
func newBaseReceiveServing(t *testing.T, serve func(checkout string) guestpb.GitServer) *baseReceive {
	t.Helper()
	dir := t.TempDir()
	r := &baseReceive{repo: filepath.Join(dir, "repos", "ws.git"), checkout: filepath.Join(dir, "guest")}
	gitOutput(t, dir, "init", "-q", "--bare", r.repo)
	gitOutput(t, dir, "init", "-q", r.checkout)
	r.write(t, "x.bin", "only in an ancestor of the fork point\n")
	r.commit(t, "add x.bin")
	gitOutput(t, r.checkout, "rm", "-q", "x.bin")
	r.commit(t, "remove x.bin")
	gitOutput(t, r.checkout, "push", "-q", r.repo, "HEAD:refs/heads/main")
	r.base = gitOutput(t, r.checkout, "rev-parse", "HEAD")
	gitOutput(t, r.checkout, "reset", "-q", "--hard", "HEAD^")
	r.write(t, "notes.txt", "a change\n")
	r.commit(t, "notes")

	// A unix socket path must fit in 108 bytes; the test's own TempDir
	// carries its name and, under make test-kvm, a longer parent.
	sockDir, err := os.MkdirTemp("", "vs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "vsock.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	guestpb.RegisterGitServer(srv, serve(r.checkout))
	go func() { _ = srv.Serve(vsockListener{listener}) }()
	t.Cleanup(srv.Stop)
	client, err := guest.DialGit(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	r.e, err = newConfiguredEngine(Config{
		ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"),
		VM: &VM{Guest: func(context.Context, domain.RunID) (*guest.Git, error) { return client, nil }},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.e.Close() })
	store := r.store(t)
	gitOutput(t, dir, "init", "-q", "--bare", store)
	if _, err = borrowObjects(store, filepath.Join(r.repo, "objects"), baseRun); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, store, "update-ref", "refs/cloudfield/base", r.base+"^{tree}")
	r.meta = runMeta{Workspace: "ws", Base: r.base, BaseBranch: "main", Branch: "cloudfield/run-ses1", VM: true}
	return r
}

func (r *baseReceive) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.checkout, path), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *baseReceive) commit(t *testing.T, message string) {
	t.Helper()
	gitOutput(t, r.checkout, "add", "-A")
	gitOutput(t, r.checkout, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", message)
}

func (r *baseReceive) store(t *testing.T) string {
	t.Helper()
	store, err := r.e.snapshotStorePath(baseRun)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// receive reports the checkout's HEAD and tree and returns the tree.
func (r *baseReceive) receive(t *testing.T) string {
	t.Helper()
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	if _, err := r.e.checkVMSnapshot(context.Background(), 0, baseRun, r.meta, r.store(t), events.RunDiffPayload{Tree: tree, Head: head}, ""); err != nil {
		t.Fatal(err)
	}
	return tree
}

// forcePush points ref in the workspace repository at an unrelated commit.
func (r *baseReceive) forcePush(t *testing.T, ref string) {
	t.Helper()
	work := t.TempDir()
	gitOutput(t, work, "init", "-q")
	if err := os.WriteFile(filepath.Join(work, "other"), []byte(ref+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, work, "add", "other")
	gitOutput(t, work, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "unrelated")
	gitOutput(t, work, "push", "-q", "--force", r.repo, "HEAD:"+ref)
}

// prune force-pushes main, so only the fork point's own history holds
// x.bin, expires the reflogs and runs the evidence prune.
func (r *baseReceive) prune(t *testing.T) {
	t.Helper()
	r.forcePush(t, "refs/heads/main")
	gitOutput(t, r.repo, "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	if err := r.e.pruneEvidence(context.Background(), "ws"); err != nil {
		t.Fatal(err)
	}
}

// readsX fails t unless the store reads x.bin of tree.
func (r *baseReceive) readsX(t *testing.T, tree string) {
	t.Helper()
	if kind := gitOutput(t, r.store(t), "cat-file", "-t", tree); kind != "tree" {
		t.Fatalf("the received snapshot tree is a %s", kind)
	}
	out, err := exec.Command("git", "-C", r.store(t), "cat-file", "-p", tree+":x.bin").CombinedOutput()
	if err != nil {
		t.Fatalf("x.bin of the received snapshot after the prune: %v: %s", err, out)
	}
}

func TestThePruneKeepsWhatAReceiveBorrowsThroughItsBase(t *testing.T) {
	r := newBaseReceive(t)
	tree := r.receive(t)
	// The session publishes its HEAD and later moves its branch off it.
	gitOutput(t, r.checkout, "push", "-q", r.repo, "HEAD:refs/heads/"+r.meta.Branch)
	r.forcePush(t, "refs/heads/"+r.meta.Branch)
	r.prune(t)
	r.readsX(t, tree)
}

// started is newBaseReceive with the session's identity record written and
// the start's pass over borrowing stores already done, as for a store made
// after the server started.
func started(t *testing.T) *baseReceive {
	t.Helper()
	r := newBaseReceive(t)
	if err := r.e.writeRunMeta(baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	r.e.markRecordedPinned(r.repo)
	return r
}

func TestThePruneKeepsWhatAVMCommitBorrowsThroughItsBase(t *testing.T) {
	r := started(t)
	if _, err := r.e.vmCommit(context.Background(), baseRun, "nothing to commit", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	r.prune(t)
	r.readsX(t, gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}"))
}

// A tree alone, with no commit to walk, makes the guest leave out nothing
// through the fork point, but a tree the workspace repository already has,
// here the fork point's parent's, is not received at all.
func TestThePruneKeepsAnOldGuestsEvidenceTreeTheRepositoryHad(t *testing.T) {
	r := started(t)
	gitOutput(t, r.checkout, "reset", "-q", "--hard", "HEAD^")
	tree, err := r.e.vmEvidenceTree(context.Background(), baseRun, r.meta, r.store(t))
	if err != nil {
		t.Fatal(err)
	}
	r.prune(t)
	r.readsX(t, tree)
}

func TestThePruneKeepsWhatAReceiveBeforeBasePinsBorrowed(t *testing.T) {
	r := newBaseReceive(t)
	if err := r.e.writeRunMeta(baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	// A receive by a server before fork-point pins: the guest left out x.bin
	// and nothing pinned the fork point.
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	if err := r.e.receiveVMObjects(context.Background(), 0, baseRun, baseRun, r.store(t), []string{tree, head}, []string{r.base}, maxVMPackBytes, math.MaxUint64, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, r.store(t), "update-ref", snapshotHistoryRoot+tree, tree)
	r.prune(t)
	r.readsX(t, tree)
}

func TestARemovedVMCheckoutKeepsNoForkPointHistory(t *testing.T) {
	r := newBaseReceive(t)
	if err := r.e.writeRunMeta(baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	tree := r.receive(t)
	gitOutput(t, r.store(t), "update-ref", snapshotHistoryRoot+tree, tree)
	x := gitOutput(t, r.checkout, "rev-parse", "HEAD:x.bin")
	release, err := r.e.detachVMStore(context.Background(), baseRun)
	release()
	if err != nil {
		t.Fatal(err)
	}
	r.prune(t)
	r.readsX(t, tree)
	if out, err := exec.Command("git", "-C", r.repo, "cat-file", "-e", x).CombinedOutput(); err == nil {
		t.Fatalf("the workspace repository still holds x.bin, which only the fork point's history and the detached store's own copy name; refs:\n%s%s",
			gitOutput(t, r.repo, "for-each-ref", "refs/cloudfield/"), out)
	}
}

func TestAReceivePinsItsBaseOnce(t *testing.T) {
	r := newBaseReceive(t)
	ref := heldPinRoot + string(baseRun)
	parents := func() string {
		t.Helper()
		return gitOutput(t, r.repo, "rev-list", "--first-parent", "--parents", ref)
	}
	r.receive(t)
	pinned := parents()
	if strings.Count(pinned, r.base) != 1 {
		t.Fatalf("the held pin after a receive:\n%s\nwant the fork point %s as a parent once", pinned, r.base)
	}
	r.write(t, "notes.txt", "another change\n")
	r.commit(t, "more notes")
	r.receive(t)
	restarted, err := New(r.e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	r.e = restarted
	r.write(t, "notes.txt", "a third change\n")
	r.commit(t, "even more notes")
	r.receive(t)
	if again := parents(); again != pinned {
		t.Fatalf("receives on the same fork point grew the held pin from\n%s\nto\n%s", pinned, again)
	}
}

// A git that cannot answer a type lookup, as when the server runs out of
// file descriptors, must not leave a fork point unpinned before the prune.
func TestAFailedTypeLookupLeavesNoForkPointUnpinned(t *testing.T) {
	r := newBaseReceive(t)
	if err := r.e.writeRunMeta(baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	if err := r.e.receiveVMObjects(context.Background(), 0, baseRun, baseRun, r.store(t), []string{tree, head}, []string{r.base}, maxVMPackBytes, math.MaxUint64, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, r.store(t), "update-ref", snapshotHistoryRoot+tree, tree)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "git-wrapper")
	script := "#!/bin/sh\ncase \"$*\" in *'cat-file -t'*) echo 'fatal: Too many open files' >&2; exit 128;; esac\n" +
		"exec " + shellQuoteMirror(realGit) + " \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r.e.cfg.GitPath = wrapper
	r.prune(t)
	r.readsX(t, tree)
}

// A HEAD the workspace repository already has, past the fork point, is
// read from the repository, not received.
func TestThePruneKeepsAHeadTheRepositoryHad(t *testing.T) {
	r := newBaseReceive(t)
	gitOutput(t, r.checkout, "reset", "-q", "--hard", r.base)
	r.write(t, "y.txt", "on main after the fork point\n")
	r.commit(t, "add y.txt")
	gitOutput(t, r.checkout, "push", "-q", r.repo, "HEAD:refs/heads/main")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	r.receive(t)
	r.prune(t)
	if out, err := exec.Command("git", "-C", r.store(t), "rev-list", "--objects", head).CombinedOutput(); err != nil {
		t.Fatalf("the history of the snapshot's HEAD %s after the prune: %v: %s", head, err, out)
	}
}

// A client may fast-forward the session branch to a commit the guest then
// checks out from upstream; the server never published it, so the
// branch naming it keeps nothing once the session publishes a reset.
func TestThePruneKeepsAHeadAClientMovedTheBranchTo(t *testing.T) {
	r := newBaseReceive(t)
	branch := "refs/heads/" + r.meta.Branch
	gitOutput(t, r.repo, "update-ref", branch, r.base)
	gitOutput(t, r.checkout, "reset", "-q", "--hard", r.base)
	r.write(t, "y.txt", "pushed by a client\n")
	r.commit(t, "add y.txt")
	gitOutput(t, r.checkout, "push", "-q", r.repo, "HEAD:"+branch)
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	r.receive(t)
	if _, err := r.e.publishVMHead(context.Background(), baseRun, baseRun, r.meta, r.base); err != nil {
		t.Fatal(err)
	}
	// The publish leaves the client's commit on the branch; the branch then
	// goes back to the fork point, so nothing of the workspace names it.
	gitOutput(t, r.repo, "update-ref", branch, r.base)
	r.prune(t)
	if out, err := exec.Command("git", "-C", r.store(t), "rev-list", "--objects", head).CombinedOutput(); err != nil {
		t.Fatalf("the history of the snapshot's HEAD %s after the prune: %v: %s", head, err, out)
	}
}

// A VM that reports a HEAD a client already pushed to the session branch
// has it staged with no copy from the VM: the store borrows the commit,
// which stays kept once the branch moves off it.
func TestThePruneKeepsAClientCommitAVMStagedWithoutACopy(t *testing.T) {
	r := newBaseReceive(t)
	branch := "refs/heads/" + r.meta.Branch
	gitOutput(t, r.repo, "update-ref", branch, r.base)
	gitOutput(t, r.checkout, "reset", "-q", "--hard", r.base)
	r.write(t, "y.txt", "pushed by a client\n")
	r.commit(t, "add y.txt")
	gitOutput(t, r.checkout, "push", "-q", r.repo, "HEAD:"+branch)
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	if _, err := r.e.publishVMHead(context.Background(), baseRun, baseRun, r.meta, head); err != nil {
		t.Fatal(err)
	}
	r.receive(t)
	gitOutput(t, r.repo, "update-ref", branch, r.base)
	r.prune(t)
	if out, err := exec.Command("git", "-C", r.store(t), "rev-list", "--objects", head).CombinedOutput(); err != nil {
		t.Fatalf("the history of the staged head %s after the prune: %v: %s", head, err, out)
	}
}

// A publish advertises the branch a client moved as a have, so the guest
// leaves out what it reaches.
func TestThePruneKeepsWhatAPublishOnAClientsCommitBorrows(t *testing.T) {
	r := newBaseReceive(t)
	branch := "refs/heads/" + r.meta.Branch
	gitOutput(t, r.repo, "update-ref", branch, r.base)
	gitOutput(t, r.checkout, "reset", "-q", "--hard", r.base)
	r.write(t, "y.txt", "pushed by a client\n")
	r.commit(t, "add y.txt")
	gitOutput(t, r.checkout, "push", "-q", r.repo, "HEAD:"+branch)
	r.write(t, "z.txt", "the session's own\n")
	r.commit(t, "add z.txt")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	ctx := context.Background()
	if _, err := r.e.publishVMHead(ctx, baseRun, baseRun, r.meta, head); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.publishVMHead(ctx, baseRun, baseRun, r.meta, r.base); err != nil {
		t.Fatal(err)
	}
	if tip := gitOutput(t, r.repo, "rev-parse", branch); tip != r.base {
		t.Fatalf("%s = %s after the reset's publish, want %s", branch, tip, r.base)
	}
	r.prune(t)
	if out, err := exec.Command("git", "-C", r.store(t), "rev-list", "--objects", head).CombinedOutput(); err != nil {
		t.Fatalf("the history of the published head %s after the prune: %v: %s", head, err, out)
	}
}

// A session whose HEAD is still its fork point wants and has the same
// commit; the fork point is pinned every time, whatever order the lookup
// takes.
func TestAForkPointThatIsAlsoWantedIsPinned(t *testing.T) {
	for i := range 30 {
		r := newBaseReceive(t)
		tree := gitOutput(t, r.repo, "rev-parse", r.base+"^{tree}")
		if err := r.e.pinBorrowed(context.Background(), r.repo, baseRun, r.meta, []string{tree, r.base}, []string{r.base}); err != nil {
			t.Fatal(err)
		}
		if parents := gitOutput(t, r.repo, "rev-list", "--parents", "-n", "1", heldPinRoot+string(baseRun)); !strings.Contains(parents, r.base) {
			t.Fatalf("receive %d: the held pin %s has no fork point %s as a parent", i, parents, r.base)
		}
	}
}
