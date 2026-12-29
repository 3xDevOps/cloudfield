package scheduler

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// The parked checkouts of a session are listed only once it has no
// sandbox. An export and a discard each act only on the exact images the
// member was shown: a stale manifest and a part of the set change nothing,
// and a discard waits while a sandbox is starting or ending.
func TestParkedCheckoutControlsActOnlyOnWhatWasShown(t *testing.T) {
	ctx := t.Context()
	data := t.TempDir()
	db, err := storetest.OpenDurable(filepath.Join(data, "server.db"))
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
	const reason = "the published commit does not hold the VM's final tree"
	entry := &supervised{runID: r.ID, end: &endIntent{Kind: endKindReleasing, Park: &parkRequest{At: time.Now().UTC(), Reason: reason}}}
	vm := &parkRuntime{restored: make(map[domain.RunID]string)}
	s := &Scheduler{cfg: Config{Git: &fakeGit{}, Runtime: vm, StateDir: data, StateObjects: objects, Store: pointRunStore{run: r}}, parks: db, images: vm, runs: map[domain.RunID]*supervised{r.ID: entry}}
	if err = s.destroyWithState(ctx, r.ID, "vm"); err != nil {
		t.Fatal(err)
	}

	status, err := s.ParkStatus(ctx, r.ID)
	if err != nil || len(status.Parked) != 0 || status.Incomplete != nil {
		t.Fatalf("status while the release runs = %+v, %v; want nothing listed", status, err)
	}
	failed := *entry.end
	failed.RemoveError, failed.RetryAt = "remove the sandbox", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	entry.end = &failed
	status, err = s.ParkStatus(ctx, r.ID)
	if err != nil || len(status.Parked) != 0 || status.Incomplete == nil || status.Incomplete.Reason != failed.RemoveError || status.Incomplete.RetryAt != "2026-01-02T03:04:05Z" || status.Incomplete.Retrying {
		t.Fatalf("status of a release that waits on its park = %+v, %v", status, err)
	}

	entry.end, entry.gone = nil, true
	var perr *protocol.Error
	if err = s.RetryPark(r.ID); !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidState {
		t.Fatalf("retry with no unfinished park: %v", err)
	}
	status, err = s.ParkStatus(ctx, r.ID)
	if err != nil || status.Incomplete != nil || len(status.Parked) != 2 {
		t.Fatalf("status with no sandbox = %+v, %v; want both checkouts", status, err)
	}
	for i, key := range []domain.RunID{r.ID, extra} {
		p, image := status.Parked[i], "disk of "+string(key)
		if p.Checkout != string(key) || p.Size != int64(len(image)) || p.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(image))) ||
			!p.Readable || p.Reason != reason || len(p.Manifest) != 64 || (p.Repo == "docs") != (key == extra) {
			t.Fatalf("parked checkout %d = %+v", i, p)
		}
	}
	shown := []protocol.ParkRef{
		{Checkout: status.Parked[0].Checkout, Manifest: status.Parked[0].Manifest},
		{Checkout: status.Parked[1].Checkout, Manifest: status.Parked[1].Manifest},
	}
	stale := []protocol.ParkRef{{Checkout: shown[0].Checkout, Manifest: strings.Repeat("0", 64)}, shown[1]}

	if _, err = s.CheckPark(ctx, r.ID, stale[0]); !errors.Is(err, errParkChanged) {
		t.Fatalf("describe a park that was not shown: %v", err)
	}
	if _, err = s.OpenPark(ctx, r.ID, stale[0]); !errors.Is(err, errParkChanged) {
		t.Fatalf("export a park that was not shown: %v", err)
	}
	meta, err := s.CheckPark(ctx, r.ID, shown[1])
	if err != nil || meta.Size != status.Parked[1].Size {
		t.Fatalf("describe the extra checkout's park = %+v, %v", meta, err)
	}
	source, err := s.OpenPark(ctx, r.ID, shown[1])
	if err != nil {
		t.Fatal(err)
	}
	image, err := io.ReadAll(source)
	if err = errors.Join(err, source.Close()); err != nil || string(image) != "disk of "+string(extra) {
		t.Fatalf("exported %q, %v", image, err)
	}
	if left, globErr := filepath.Glob(filepath.Join(data, ".park-*")); globErr != nil || len(left) != 0 {
		t.Fatalf("the export left %v, %v", left, globErr)
	}

	for name, refs := range map[string][]protocol.ParkRef{"a stale manifest": stale, "part of the set": shown[:1]} {
		if err = s.DiscardParks(ctx, r.ID, refs, member.ID); !errors.Is(err, errParkChanged) {
			t.Fatalf("discard of %s: %v", name, err)
		}
	}
	if err = s.DiscardParks(ctx, r.ID, nil, member.ID); !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("discard of nothing: %v", err)
	}
	entry.gone = false
	if err = s.DiscardParks(ctx, r.ID, shown, member.ID); !errors.Is(err, errKeptBusy) {
		t.Fatalf("discard while the session has a sandbox: %v", err)
	}
	entry.gone = true
	if selected, readErr := db.SelectedParks(ctx, r.ID); readErr != nil || len(selected) != 2 {
		t.Fatalf("the refused discards left %+v, %v", selected, readErr)
	}
	if err = s.DiscardParks(ctx, r.ID, shown, member.ID); err != nil {
		t.Fatal(err)
	}
	status, err = s.ParkStatus(ctx, r.ID)
	if err != nil || len(status.Parked) != 0 {
		t.Fatalf("status after the discard = %+v, %v", status, err)
	}
	if err = s.DiscardParks(ctx, r.ID, shown, member.ID); !errors.Is(err, errParkChanged) {
		t.Fatalf("a second discard: %v", err)
	}
}

// A start restores the first of two parked checkouts and fails on the
// second, which leaves the first disk on the server for the next start. A
// discard then is refused and changes nothing: the disk may hold more than
// the image, and a discard that left it would be reused by the next start.
// Resume keeps that disk as it is and restores only the missing one, and
// once no checkout is left on the server the same discard goes through.
func TestParkedCheckoutDiscardWaitsWhileACheckoutIsOnTheServer(t *testing.T) {
	ctx := t.Context()
	data := t.TempDir()
	db, err := storetest.OpenDurable(filepath.Join(data, "server.db"))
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
	entry := &supervised{runID: r.ID, end: &endIntent{Kind: endKindReleasing, Park: &parkRequest{At: time.Now().UTC()}}}
	vm := &parkRuntime{restored: make(map[domain.RunID]string)}
	git := &fakeGit{keptCheckouts: make(map[domain.RunID]gitengine.KeptRunCheckout)}
	s := &Scheduler{cfg: Config{Git: git, Runtime: vm, StateDir: data, StateObjects: objects, Store: pointRunStore{run: r}}, parks: db, images: vm, runs: map[domain.RunID]*supervised{r.ID: entry}}
	if err = s.destroyWithState(ctx, r.ID, "vm"); err != nil {
		t.Fatal(err)
	}
	entry.end, entry.gone = nil, true
	status, err := s.ParkStatus(ctx, r.ID)
	if err != nil || len(status.Parked) != 2 {
		t.Fatalf("status with no sandbox = %+v, %v; want both checkouts", status, err)
	}
	shown := []protocol.ParkRef{
		{Checkout: status.Parked[0].Checkout, Manifest: status.Parked[0].Manifest},
		{Checkout: status.Parked[1].Checkout, Manifest: status.Parked[1].Manifest},
	}

	vm.slow = func(_ context.Context, key domain.RunID) error {
		if key == extra {
			return errors.New("no room for the disk")
		}
		return nil
	}
	fresh := gitengine.Reopened{{Key: r.ID, How: gitengine.ReopenAtTip}, {Key: extra, How: gitengine.ReopenAtTip}}
	reopened, err := s.restoreCheckoutParks(ctx, &r, fresh, "")
	if err == nil || !reopened[0].Restored || reopened[1].Restored {
		t.Fatalf("a start that fails on the second disk = %+v, %v", reopened, err)
	}
	// The failed start keeps the disk it restored, and work lands on it.
	git.keptCheckouts[r.ID] = gitengine.KeptRunCheckout{Kept: true, VM: true}
	vm.restored[r.ID] = "newer work"

	var perr *protocol.Error
	if err = s.DiscardParks(ctx, r.ID, shown, member.ID); !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "Resume") {
		t.Fatalf("discard while a checkout is on the server = %v; want it refused with what to do", err)
	}
	if selected, readErr := db.SelectedParks(ctx, r.ID); readErr != nil || len(selected) != 2 {
		t.Fatalf("the refused discard left %+v, %v", selected, readErr)
	}
	if status, err = s.ParkStatus(ctx, r.ID); err != nil || len(status.Parked) != 2 {
		t.Fatalf("status after the refused discard = %+v, %v", status, err)
	}

	vm.slow = nil
	kept := gitengine.Reopened{{Key: r.ID, How: gitengine.ReopenReused}, {Key: extra, How: gitengine.ReopenAtTip}}
	if reopened, err = s.restoreCheckoutParks(ctx, &r, kept, ""); err != nil || reopened[0].Restored || !reopened[1].Restored {
		t.Fatalf("the next start = %+v, %v; want only the missing disk restored", reopened, err)
	}
	if vm.restored[r.ID] != "newer work" || vm.restored[extra] != "disk of "+string(extra) {
		t.Fatalf("disks after the next start = %v", vm.restored)
	}

	// The extra checkout alone on the server refuses it too.
	delete(git.keptCheckouts, r.ID)
	git.keptCheckouts[extra] = gitengine.KeptRunCheckout{Kept: true, VM: true}
	if err = s.DiscardParks(ctx, r.ID, shown, member.ID); !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidState {
		t.Fatalf("discard while the extra checkout is on the server = %v", err)
	}
	delete(git.keptCheckouts, extra)
	if err = s.DiscardParks(ctx, r.ID, shown, member.ID); err != nil {
		t.Fatalf("discard with no checkout on the server: %v", err)
	}
	if selected, readErr := db.SelectedParks(ctx, r.ID); readErr != nil || len(selected) != 0 {
		t.Fatalf("the discard left %+v, %v", selected, readErr)
	}
}

// A server that parks nothing answers every control as not available.
func TestParkedCheckoutControlsAreOffWithoutParking(t *testing.T) {
	s := &Scheduler{}
	if s.ParksOn() {
		t.Fatal("parks on with no store")
	}
	_, statusErr := s.ParkStatus(t.Context(), "run-1")
	_, checkErr := s.CheckPark(t.Context(), "run-1", protocol.ParkRef{})
	_, openErr := s.OpenPark(t.Context(), "run-1", protocol.ParkRef{})
	for name, err := range map[string]error{
		"status": statusErr, "describe": checkErr, "export": openErr, "retry": s.RetryPark("run-1"),
		"discard": s.DiscardParks(t.Context(), "run-1", []protocol.ParkRef{{Checkout: "run-1"}}, "mem-1"),
	} {
		if !errors.Is(err, errParksOff) {
			t.Fatalf("%s with parking off: %v", name, err)
		}
	}
}
