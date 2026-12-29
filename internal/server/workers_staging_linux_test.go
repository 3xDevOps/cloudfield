//go:build linux

package server

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const packsRun = "run-0000000001"

// packWriter answers a pack whose bytes differ at every call, as git's
// do, and counts the calls.
type packWriter struct{ calls int }

func (p *packWriter) write(w io.Writer) (string, error) {
	p.calls++
	_, err := w.Write([]byte{byte(p.calls), 'p', 'a', 'c', 'k'})
	return "", err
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

// A stage sends the checkout its generation's create named, also from
// another value over the same directory, as after a restart. A create
// that names a checkout this server did not answer, or another one than
// the generation's first create did, is refused.
func TestAStageSendsTheCheckoutItsCreateNamed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	packs, pack := &checkoutPacks{dir: dir}, &packWriter{}
	if _, err := packs.named(packsRun, 1); err == nil {
		t.Fatal("a checkout was answered for a generation nothing was staged for")
	}
	answered, err := packs.stage(packsRun, 1, "c1", "work", "main", pack.write)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = packs.named(packsRun, 1); err == nil {
		t.Fatal("a checkout was answered before any create named it")
	}
	sent := proto.CloneOf(answered)
	sent.Target, sent.Uid, sent.Gid = "/work", 1000, 1001
	for name, change := range map[string]func(*hostpb.CheckoutStage){
		"another origin": func(c *hostpb.CheckoutStage) { c.Origin = "https://example.org/other.git" },
		"another pack":   func(c *hostpb.CheckoutStage) { c.PackDigest = "sha256:00" },
		"another commit": func(c *hostpb.CheckoutStage) { c.Commit = "c2" },
		"another branch": func(c *hostpb.CheckoutStage) { c.Branch = "other" },
		"no place":       func(c *hostpb.CheckoutStage) { c.Target = "" },
		"a relative one": func(c *hostpb.CheckoutStage) { c.Target = "work" },
	} {
		other := proto.CloneOf(sent)
		change(other)
		if err = packs.name(packsRun, 1, other); err == nil {
			t.Fatalf("a create that names %s was taken", name)
		}
	}
	if err = packs.name(packsRun, 2, sent); err == nil {
		t.Fatal("a create of a generation nothing was staged for was taken")
	}
	for range 2 {
		if err = packs.name(packsRun, 1, sent); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (&checkoutPacks{dir: dir}).named(packsRun, 1)
	if err != nil || !proto.Equal(got, sent) {
		t.Fatalf("after a restart the checkout is %v, %v; want %v", got, err, sent)
	}
	moved := proto.CloneOf(sent)
	moved.Uid = 2000
	if err = packs.name(packsRun, 1, moved); err == nil {
		t.Fatal("a second create named another owner under the same generation")
	}
	again, err := packs.stage(packsRun, 1, "c1", "work", "main", pack.write)
	if err != nil || !proto.Equal(again, answered) {
		t.Fatalf("the stage answered after a create is %v, %v; want it without the create's own fields", again, err)
	}
}

// A confirmed release removes what was kept for the session's creates up
// to its generation, and nothing of a later one.
func TestAReleaseForgetsTheCheckoutsItLeftBehind(t *testing.T) {
	t.Parallel()
	packs, pack := &checkoutPacks{dir: t.TempDir()}, &packWriter{}
	if _, err := packs.stage(packsRun, 2, "c1", "work", "main", pack.write); err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(packs.dir, packsRun, "3")
	if err := os.MkdirAll(later, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := packs.forget(packsRun, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(packs.dir, packsRun, "2")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the released generation is still kept: %v", err)
	}
	if _, err := os.Stat(later); err != nil {
		t.Fatalf("a later generation went with the release: %v", err)
	}
	if err := packs.forget("run-0000000009", 1); err != nil {
		t.Fatalf("forget of a session nothing is kept for: %v", err)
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

// A session returns only under the create this controller stored as made
// for the very generation its release names: a create of another worker,
// session, generation or controller, and one never answered as made, give
// no create ID, whatever the session is placing with now.
func TestAReturnIsBoundToTheReleasedGenerationsCreate(t *testing.T) {
	t.Parallel()
	scope := workerplacement.Scope{Operator: "example-operator", Cell: "cell-1", Team: "team-a", Controller: "controller-a", Epoch: 3}
	src := store.WorkerReturn{Generation: 2, Worker: "worker-a", Operation: "op-1", Wake: 1}
	whole := workerplacement.Reservation{
		Operator: scope.Operator, Worker: "worker-a", Seq: 4, OrderRef: "ref",
		Request: workerplacement.Request{IssuedAt: signed.At(time.Now()), CreateBy: signed.At(time.Now().Add(time.Minute)),
			Cell: scope.Cell, Team: scope.Team, Controller: scope.Controller, Session: packsRun, Generation: 2, CreateID: "create-2"},
		Create: workerplacement.Call{ID: "c", Seq: 2, State: hostcall.StatusDone},
	}
	if got, err := madeCreate(whole, true, scope, packsRun, src.Generation, src.Worker); err != nil || got != "create-2" {
		t.Fatalf("the released generation's create is %q, %v", got, err)
	}
	// An epoch that moved on since the create still names the controller.
	later := scope
	later.Epoch = 9
	if got, err := madeCreate(whole, true, later, packsRun, src.Generation, src.Worker); err != nil || got != "create-2" {
		t.Fatalf("at a later epoch the create is %q, %v", got, err)
	}
	if _, err := madeCreate(whole, false, scope, packsRun, src.Generation, src.Worker); err == nil {
		t.Fatal("a reservation that is not stored gave a create")
	}
	for name, change := range map[string]func(*workerplacement.Reservation){
		"no worker selected":   func(r *workerplacement.Reservation) { r.Worker = "" },
		"another worker":       func(r *workerplacement.Reservation) { r.Worker = "worker-b" },
		"a create only sent":   func(r *workerplacement.Reservation) { r.Create.State = workerplacement.Sent },
		"a create never sent":  func(r *workerplacement.Reservation) { r.Create.State = "" },
		"a refused create":     func(r *workerplacement.Reservation) { r.Create.State = hostcall.StatusRefused },
		"another operator":     func(r *workerplacement.Reservation) { r.Operator = "other" },
		"another cell":         func(r *workerplacement.Reservation) { r.Request.Cell = "cell-2" },
		"another team":         func(r *workerplacement.Reservation) { r.Request.Team = "team-b" },
		"another controller":   func(r *workerplacement.Reservation) { r.Request.Controller = "controller-b" },
		"another session":      func(r *workerplacement.Reservation) { r.Request.Session = "run-0000000002" },
		"the later generation": func(r *workerplacement.Reservation) { r.Request.Generation = 3 },
		"no create ID":         func(r *workerplacement.Reservation) { r.Request.CreateID = "" },
	} {
		r := whole
		change(&r)
		if got, err := madeCreate(r, true, scope, packsRun, src.Generation, src.Worker); err == nil {
			t.Fatalf("%s gave the create %q", name, got)
		}
	}
}
