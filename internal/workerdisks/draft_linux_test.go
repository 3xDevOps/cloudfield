package workerdisks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

func TestWorkerDraftOnlyBindsItsOwnCreate(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	p := New(root, nil, "state", "/state")
	b := hostvm.Binding{Team: teamA, Run: "terminal-" + markA, Generation: 1, Create: "create-a"}
	if _, err := p.Draft(ctx, b); err == nil {
		t.Fatal("unstaged draft opened")
	}
	if err := p.StageDraft(ctx, b, nil); err != nil {
		t.Fatal(err)
	}
	p = New(root, nil, "state", "/state")
	if err := p.StageDraft(ctx, b, nil); err != nil {
		t.Fatal(err)
	}
	dir, err := p.Draft(ctx, b)
	if err != nil || dir != filepath.Join(root, "teams", teamA.String(), "disks", "state", b.Run, "1") {
		t.Fatalf("draft directory: %q %v", dir, err)
	}
	if claims, claimErr := p.Claims(); claimErr != nil || len(claims) != 1 || claims[0].Create != b.Create {
		t.Fatal("missing draft claim")
	}
	other := b
	other.Create = "create-b"
	if p.StageDraft(ctx, other, nil) == nil || p.Discard(ctx, other) == nil {
		t.Fatal("another create claimed the disk")
	}
	for _, wrong := range []hostvm.Binding{
		other,
		{Team: teamB, Run: b.Run, Generation: 1, Create: b.Create},
		{Team: teamA, Run: b.Run, Generation: 2, Create: b.Create},
		{Team: teamA, Run: b.Run, Generation: 1, Create: b.Create, Checkout: bindingOf(teamA, 1).Checkout},
	} {
		if _, err = p.Draft(ctx, wrong); err == nil {
			t.Fatal("another binding resolved the draft")
		}
	}
	if err = os.WriteFile(filepath.Join(dir, stateDisk), []byte("modified"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Draft(ctx, b); err == nil {
		t.Fatal("fresh create reused an existing disk")
	}
	if err = p.Mark(ctx, b.Team, b.Run, 1, markA); err != nil {
		t.Fatal(err)
	}
	if err = p.Drop(ctx, b.Team, b.Run, 1, markB); err == nil || !present(t, dir) {
		t.Fatal("another removal dropped the draft")
	}
	if err = p.Drop(ctx, b.Team, b.Run, 1, markA); err != nil || present(t, dir) {
		t.Fatalf("drop: %v", err)
	}
	if claims, claimErr := p.Claims(); claimErr != nil || len(claims) != 0 {
		t.Fatal("draft claim left after drop")
	}
}

func TestWorkerDraftRestoreRefusesPartialAndChangedDisks(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	p := New(root, nil, "state", "/state")
	b := hostvm.Binding{Team: teamA, Run: "terminal-" + markA, Generation: 2, Create: "restore"}
	image := bytesImage([]byte("partial"))
	if p.StageDraft(ctx, b, nil) == nil || p.StageDraft(ctx, b, &image) == nil {
		t.Fatal("restore accepted missing or short image")
	}
	image.Size = vm.DraftDiskBytes
	if err := p.StageDraft(ctx, b, &image); err == nil {
		t.Fatal("partial transfer accepted")
	}
	disks, disk, err := p.draftPaths(b)
	if err != nil || present(t, disk) || present(t, recordPath(disks, b.Run)) {
		t.Fatalf("partial transfer published: %v", err)
	}
	if _, err = p.Draft(ctx, b); err == nil {
		t.Fatal("partial transfer opened")
	}
	if err = p.Discard(ctx, b); err != nil {
		t.Fatal(err)
	}
	// A sparse disk and its recorded identity stand in for an already
	// verified 64 GiB transfer across a worker restart.
	rec := recordOf(b)
	rec.DraftDigest = strings.Repeat("a", 64)
	if err = p.claimRecord(disks, rec); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(disk, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(disk, vm.DraftDiskBytes); err != nil {
		t.Fatal(err)
	}
	if rec.DraftFile, err = draftFile(disk); err != nil {
		t.Fatal(err)
	}
	if err = rec.bind(disks); err != nil {
		t.Fatal(err)
	}
	p = New(root, nil, "state", "/state")
	if dir, openErr := p.Draft(ctx, b); openErr != nil || dir != filepath.Dir(disk) {
		t.Fatalf("reopen: %v", openErr)
	}
	if err = p.StageDraft(ctx, b, &image); err == nil {
		t.Fatal("different disk accepted on replay")
	}
	f, err := os.OpenFile(disk, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write([]byte("changed"))
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Draft(ctx, b); err == nil {
		t.Fatal("modified disk opened")
	}
	if err = os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Draft(ctx, b); err == nil {
		t.Fatal("missing restore became a fresh disk")
	}
	if err = os.Symlink(filepath.Join(root, "outside"), disk); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Draft(ctx, b); err == nil {
		t.Fatal("symlink opened")
	}
}
