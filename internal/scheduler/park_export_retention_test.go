package scheduler

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// replacementRuntime parks the checkouts a resume made again from the
// branch, whose bytes differ from the first sandbox's.
type replacementRuntime struct{ *parkRuntime }

func (v replacementRuntime) FlattenVMCheckout(_ context.Context, key domain.RunID, dst string) (gitengine.FlatDisk, error) {
	if !v.stopped || v.removed {
		return gitengine.FlatDisk{}, errors.New("cannot read disk")
	}
	data := []byte("replacement disk of " + key)
	return gitengine.FlatDisk{Path: dst, Digest: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}, os.WriteFile(dst, data, 0o600)
}

// An image no reader could open is the only copy of its work. Resume
// starts that checkout from the branch, and neither the ordinary release
// of the resumed sandbox, which finds the new checkout on the server, nor
// a later park of the same checkout takes it from its member: across a
// restart it is still listed, exported byte for byte and discarded only
// as part of exactly what the member was shown.
func TestUnreadableParkStaysForExportAfterLaterReleases(t *testing.T) {
	ctx := t.Context()
	data := t.TempDir()
	dbPath := filepath.Join(data, "server.db")
	db, err := store.OpenDurable(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	objects, err := artifact.OpenLocal(data)
	if err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Member", PublicKey: testPublicKey(t), Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	r := domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "park", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err = db.CreateRun(ctx, &r); err != nil {
		t.Fatal(err)
	}
	extra := domain.RepoKey(r.ID, 1)
	r.Extras = []domain.RunRepo{{Key: extra, Name: "docs"}}
	git := &fakeGit{keptCheckouts: make(map[domain.RunID]gitengine.KeptRunCheckout)}
	at := time.Now().UTC()

	rescued := parkRequest{At: at, Reason: "the rescue VM could not mount the disk", Unreadable: []domain.RunID{extra}}
	entry := &supervised{runID: r.ID, end: &endIntent{Kind: endKindReleasing, Park: &rescued}}
	vm := &parkRuntime{restored: make(map[domain.RunID]string)}
	s := &Scheduler{cfg: Config{Git: git, Runtime: vm, StateDir: data, StateObjects: objects, Store: pointRunStore{run: r}}, parks: db, images: vm, runs: map[domain.RunID]*supervised{r.ID: entry}}
	if err = s.destroyWithState(ctx, r.ID, "vm"); err != nil {
		t.Fatal(err)
	}
	if err = s.checkParkSelection(ctx, r.ID, rescued); err != nil {
		t.Fatal(err)
	}
	entry.end, entry.gone = nil, true
	status, err := s.ParkStatus(ctx, r.ID)
	if err != nil || len(status.Parked) != 2 || status.Parked[1].Checkout != string(extra) || status.Parked[1].Readable {
		t.Fatalf("status after the rescue = %+v, %v", status, err)
	}
	unreadable := protocol.ParkRef{Checkout: status.Parked[1].Checkout, Manifest: status.Parked[1].Manifest}

	// Resume restores the readable image and makes the extra again from
	// the branch. The resumed sandbox's verified carry then supersedes
	// the readable image only.
	reopened, err := s.restoreCheckoutParks(ctx, &r, gitengine.Reopened{{Key: r.ID, How: gitengine.ReopenAtTip}, {Key: extra, How: gitengine.ReopenAtTip}}, "")
	if err != nil || !reopened[0].Restored || reopened[1].Restored {
		t.Fatalf("resume = %+v, %v; want only the readable image restored", reopened, err)
	}
	if err = s.parks.SupersedeParks(ctx, r.ID, checkoutKeys(&r)); err != nil {
		t.Fatal(err)
	}

	// The ordinary release of the resumed sandbox finds both new
	// checkouts on the server before it removes them.
	git.keptCheckouts[r.ID] = gitengine.KeptRunCheckout{Kept: true, VM: true}
	git.keptCheckouts[extra] = gitengine.KeptRunCheckout{Kept: true, VM: true}
	if err = s.retireCheckoutSelection(ctx, &r); err != nil {
		t.Fatal(err)
	}
	if reopened, err = s.restoreCheckoutParks(ctx, &r, gitengine.Reopened{{Key: r.ID, How: gitengine.ReopenReused}, {Key: extra, How: gitengine.ReopenReused}}, ""); err != nil || reopened[0].Restored || reopened[1].Restored {
		t.Fatalf("a later resume = %+v, %v; want the checkouts on the server reused", reopened, err)
	}
	delete(git.keptCheckouts, r.ID)
	delete(git.keptCheckouts, extra)

	reopen := func() *Scheduler {
		t.Helper()
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
		if db, err = store.OpenDurable(dbPath); err != nil {
			t.Fatal(err)
		}
		entry = &supervised{runID: r.ID, gone: true}
		return &Scheduler{cfg: Config{Git: git, Runtime: vm, StateDir: data, StateObjects: objects, Store: pointRunStore{run: r}}, parks: db, images: vm, runs: map[domain.RunID]*supervised{r.ID: entry}}
	}
	exported := func(s *Scheduler, ref protocol.ParkRef) string {
		t.Helper()
		source, openErr := s.OpenPark(ctx, r.ID, ref)
		if openErr != nil {
			t.Fatalf("export %+v: %v", ref, openErr)
		}
		image, readErr := io.ReadAll(source)
		if readErr = errors.Join(readErr, source.Close()); readErr != nil {
			t.Fatal(readErr)
		}
		return string(image)
	}
	listed := func(s *Scheduler, want int) []protocol.ParkRef {
		t.Helper()
		shown, statusErr := s.ParkStatus(ctx, r.ID)
		if statusErr != nil || len(shown.Parked) != want {
			t.Fatalf("status = %+v, %v; want %d images", shown, statusErr, want)
		}
		refs := make([]protocol.ParkRef, 0, want)
		for _, p := range shown.Parked {
			refs = append(refs, protocol.ParkRef{Checkout: p.Checkout, Manifest: p.Manifest})
		}
		return refs
	}

	s = reopen()
	if refs := listed(s, 1); refs[0] != unreadable {
		t.Fatalf("after the release the member is shown %+v; want the unreadable image %+v", refs, unreadable)
	}
	if image := exported(s, unreadable); image != "disk of "+string(extra) {
		t.Fatalf("exported %q after the release", image)
	}

	// The next sandbox's carry fails, so its release parks both of its
	// checkouts, which Resume will use, beside the unreadable image.
	next := parkRequest{At: at.Add(time.Hour)}
	vm = &parkRuntime{restored: make(map[domain.RunID]string)}
	replacement := replacementRuntime{vm}
	entry.end, entry.gone = &endIntent{Kind: endKindReleasing, Park: &next}, false
	s.cfg.Runtime, s.images = replacement, replacement
	if err = s.destroyWithState(ctx, r.ID, "vm"); err != nil {
		t.Fatal(err)
	}
	if err = s.checkParkSelection(ctx, r.ID, next); err != nil {
		t.Fatal(err)
	}

	s = reopen()
	refs := listed(s, 3)
	images := make(map[string]string)
	for _, ref := range refs {
		images[ref.Manifest] = exported(s, ref)
	}
	if images[unreadable.Manifest] != "disk of "+string(extra) {
		t.Fatalf("after a later park the images are %v; want the unreadable one %s", images, unreadable.Manifest)
	}
	if reopened, err = s.restoreCheckoutParks(ctx, &r, gitengine.Reopened{{Key: r.ID, How: gitengine.ReopenAtTip}, {Key: extra, How: gitengine.ReopenAtTip}}, ""); err != nil || !reopened[0].Restored || !reopened[1].Restored {
		t.Fatalf("resume after the later park = %+v, %v", reopened, err)
	}
	if vm.restored[r.ID] != "replacement disk of "+string(r.ID) || vm.restored[extra] != "replacement disk of "+string(extra) {
		t.Fatalf("resume restored %v; want the later park's disks", vm.restored)
	}

	var without []protocol.ParkRef
	for _, ref := range refs {
		if ref != unreadable {
			without = append(without, ref)
		}
	}
	if err = s.DiscardParks(ctx, r.ID, without, member.ID); !errors.Is(err, errParkChanged) {
		t.Fatalf("discard that leaves out the unreadable image: %v", err)
	}
	if err = s.DiscardParks(ctx, r.ID, refs, member.ID); err != nil {
		t.Fatalf("discard of every image shown: %v", err)
	}
	if kept, keptErr := db.HasParkedCheckouts(ctx, r.ID); keptErr != nil || kept {
		t.Fatalf("after the discard images kept = %t, %v", kept, keptErr)
	}
}
