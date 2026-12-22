//go:build linux

package server

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
)

const packsRun = "run-0000000001"

// packWriter answers a pack whose bytes differ at every call, as git's
// do, and counts the calls.
type packWriter struct{ calls int }

func (p *packWriter) write(w io.Writer) error {
	p.calls++
	_, err := w.Write([]byte{byte(p.calls), 'p', 'a', 'c', 'k'})
	return err
}

// A generation's checkout is packed once: every later answer names the
// same digest, also from another value over the same directory, as after
// a restart.
func TestACheckoutIsPackedOnceForAGeneration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs, pack := &checkoutPacks{dir: dir}, &packWriter{}
	first, err := packs.stage(packsRun, 1, "c1", "work", "main", pack.write)
	if err != nil {
		t.Fatal(err)
	}
	if first.GetPackDigest() == "" || first.GetCommit() != "c1" || first.GetBranch() != "work" || first.GetBaseBranch() != "main" || first.GetTarget() != "" {
		t.Fatalf("the checkout is %v", first)
	}
	again, err := (&checkoutPacks{dir: dir}).stage(packsRun, 1, "c1", "work", "main", pack.write)
	if err != nil || !proto.Equal(first, again) || pack.calls != 1 {
		t.Fatalf("the second answer is %v, %v after %d packs; want the first answer and one pack", again, err, pack.calls)
	}
	open, size, err := packs.open(packsRun, 1, first.GetPackDigest())
	if err != nil {
		t.Fatal(err)
	}
	f, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if got, readErr := io.ReadAll(f); readErr != nil || string(got) != "\x01pack" || size != 5 {
		t.Fatalf("the kept pack is %q of size %d, %v", got, size, readErr)
	}
}

// A generation that was answered from one base is refused for another,
// and its pack is asked for only by the digest it was answered with.
func TestACheckoutNeverChangesUnderItsGeneration(t *testing.T) {
	t.Parallel()
	packs, pack := &checkoutPacks{dir: t.TempDir()}, &packWriter{}
	first, err := packs.stage(packsRun, 1, "c1", "work", "main", pack.write)
	if err != nil {
		t.Fatal(err)
	}
	for name, ask := range map[string][3]string{
		"another commit":      {"c2", "work", "main"},
		"another branch":      {"c1", "other", "main"},
		"another base branch": {"c1", "work", "trunk"},
	} {
		if _, err = packs.stage(packsRun, 1, ask[0], ask[1], ask[2], pack.write); err == nil {
			t.Fatalf("%s was answered under the same generation", name)
		}
	}
	if pack.calls != 1 {
		t.Fatalf("%d packs were written; want one", pack.calls)
	}
	if _, _, err = packs.open(packsRun, 1, "sha256:0000"); err == nil {
		t.Fatal("a pack was opened under a digest it was not answered with")
	}
	if _, _, err = packs.open(packsRun, 2, first.GetPackDigest()); err == nil {
		t.Fatal("a pack was opened for a generation that has none")
	}
	if _, _, err = packs.open("../"+packsRun, 1, first.GetPackDigest()); err == nil {
		t.Fatal("a pack was opened for a name that is no session id")
	}
}

// Once dropped, a pack is gone for good: the generation still answers its
// checkout, no pack is written anew, and no stage opens one.
func TestADroppedPackIsNeverWrittenAgain(t *testing.T) {
	t.Parallel()
	packs, pack := &checkoutPacks{dir: t.TempDir()}, &packWriter{}
	first, err := packs.stage(packsRun, 1, "c1", "work", "main", pack.write)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = packs.drop(packsRun, 1); err != nil {
			t.Fatal(err)
		}
	}
	again, err := packs.stage(packsRun, 1, "c1", "work", "main", pack.write)
	if err != nil || !proto.Equal(first, again) || pack.calls != 1 {
		t.Fatalf("after the drop the answer is %v, %v after %d packs; want the first answer and one pack", again, err, pack.calls)
	}
	if _, _, err = packs.open(packsRun, 1, first.GetPackDigest()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open after the drop: %v; want the pack gone", err)
	}
	if err = packs.drop(packsRun, 7); err != nil {
		t.Fatalf("drop of a generation never staged: %v", err)
	}
}

// A later generation's checkout removes what earlier ones left, and a
// pack that was spooled with no record is not answered.
func TestALaterGenerationRemovesTheEarlier(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs, pack := &checkoutPacks{dir: dir}, &packWriter{}
	if _, err := packs.stage(packsRun, 1, "c1", "work", "main", pack.write); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(dir, packsRun, "2")
	if err := os.MkdirAll(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "pack-left"), []byte("left"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := packs.stage(packsRun, 2, "c1", "work", "main", pack.write)
	if err != nil || pack.calls != 2 {
		t.Fatalf("generation 2: %v, %v after %d packs", second, err, pack.calls)
	}
	if _, err = os.Stat(filepath.Join(dir, packsRun, "1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("generation 1 is still kept: %v", err)
	}
	if _, err = os.Stat(filepath.Join(orphan, "pack-left")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a pack no record names is still kept: %v", err)
	}
	if _, _, err = packs.open(packsRun, 2, second.GetPackDigest()); err != nil {
		t.Fatal(err)
	}
}

// A stage sends the checkout of the spec its generation's create was last
// asked with, and none for another generation.
func TestAStageSendsTheCheckoutItsCreateNamed(t *testing.T) {
	t.Parallel()
	specs := &specCheckouts{held: map[domain.RunID]specCheckout{}}
	sent := &hostpb.CheckoutStage{PackDigest: "sha256:aa", Commit: "c1", Branch: "work", BaseBranch: "main", Target: "/work", Uid: 1000, Gid: 1000}
	specs.keep(packsRun, 2, sent)
	sent.Target = "/elsewhere"
	got, err := specs.of(packsRun, 2)
	if err != nil || got.GetTarget() != "/work" || got.GetUid() != 1000 {
		t.Fatalf("the kept checkout is %v, %v", got, err)
	}
	if _, err = specs.of(packsRun, 1); err == nil {
		t.Fatal("a checkout was answered for a generation no create was asked for")
	}
	if _, err = specs.of("run-0000000002", 2); err == nil {
		t.Fatal("a checkout was answered for another session")
	}
}

// Only a session with one repository, on a branch of its own from a
// recorded base, is a worker's to take.
func TestOnlyASessionAWorkerCanMakeIsTaken(t *testing.T) {
	t.Parallel()
	whole := domain.Run{ID: packsRun, Branch: "work", BaseBranch: "main", BaseCommit: "c1"}
	if err := takes(&whole); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*domain.Run){
		"a spare":             func(r *domain.Run) { r.Spare = true },
		"a second repository": func(r *domain.Run) { r.Extras = []domain.RunRepo{{}} },
		"no base commit":      func(r *domain.Run) { r.BaseCommit = "" },
		"no base branch":      func(r *domain.Run) { r.BaseBranch = "" },
		"no branch":           func(r *domain.Run) { r.Branch = "" },
		"its base's branch":   func(r *domain.Run) { r.Branch = "main" },
	} {
		r := whole
		change(&r)
		if err := takes(&r); err == nil {
			t.Fatalf("%s was taken", name)
		}
	}
}
