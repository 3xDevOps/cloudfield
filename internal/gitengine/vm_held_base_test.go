package gitengine

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// packingGuest is a VM git service older than Counted whose Objects packs
// from checkout what the wants reach and the haves do not, as the guest's
// does.
type packingGuest struct {
	guestpb.UnimplementedGitServer
	checkout string
}

func (g packingGuest) Objects(req *guestpb.ObjectsRequest, stream grpc.ServerStreamingServer[guestpb.Chunk]) error {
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

	socket := filepath.Join(t.TempDir(), "vsock.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	guestpb.RegisterGitServer(srv, packingGuest{checkout: r.checkout})
	go func() { _ = srv.Serve(vsockListener{listener}) }()
	t.Cleanup(srv.Stop)
	client, err := guest.DialGit(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	r.e, err = New(Config{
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
	gitOutput(t, store, "update-ref", "refs/aether/base", r.base+"^{tree}")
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
	if _, err := r.e.checkVMSnapshot(context.Background(), baseRun, r.meta, r.store(t), events.RunDiffPayload{Tree: tree, Head: head}, ""); err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestThePruneKeepsWhatAReceiveBorrowsThroughItsBase(t *testing.T) {
	r := newBaseReceive(t)
	tree := r.receive(t)
	// The session publishes its HEAD and later moves its branch off it, and
	// main is force-pushed: only the fork point's own history held x.bin.
	gitOutput(t, r.checkout, "push", "-q", r.repo, "HEAD:refs/heads/"+r.meta.Branch)
	forcePush := func(ref string) {
		work := t.TempDir()
		gitOutput(t, work, "init", "-q")
		if err := os.WriteFile(filepath.Join(work, "other"), []byte(ref+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOutput(t, work, "add", "other")
		gitOutput(t, work, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "unrelated")
		gitOutput(t, work, "push", "-q", "--force", r.repo, "HEAD:"+ref)
	}
	forcePush("refs/heads/" + r.meta.Branch)
	forcePush("refs/heads/main")
	gitOutput(t, r.repo, "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	if err := r.e.pruneEvidence(context.Background(), "ws"); err != nil {
		t.Fatal(err)
	}
	if kind := gitOutput(t, r.store(t), "cat-file", "-t", tree); kind != "tree" {
		t.Fatalf("the received snapshot tree is a %s", kind)
	}
	out, err := exec.Command("git", "-C", r.store(t), "cat-file", "-p", tree+":x.bin").CombinedOutput()
	if err != nil {
		t.Fatalf("x.bin of the received snapshot after the prune: %v: %s", err, out)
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
