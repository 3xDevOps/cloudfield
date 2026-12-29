package workersample

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

func TestObserveKnownFolderExclusionsV1(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	teams := filepath.Join(data, "teams")
	a := filepath.Join(teams, teamA.String())
	b := filepath.Join(teams, teamB.String())
	storeFile(t, filepath.Join(a, "disk"), 4096)
	storeFile(t, filepath.Join(b, "disk"), 8192)
	outside := filepath.Join(root, "other", "disk")
	storeFile(t, outside, 16384)

	// Model visible files at two known bind targets without mounting.
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	folders := map[string]bool{a: true, b: true}
	for target, source := range map[string]string{
		filepath.Join(data, "view"):  a,
		filepath.Join(data, "other"): filepath.Dir(outside),
	} {
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(source, "disk"), filepath.Join(target, "disk")); err != nil {
			t.Fatal(err)
		}
		if _, err := unix.InotifyAddWatch(fd, target, unix.IN_OPEN); err != nil {
			t.Fatal(err)
		}
		folders[target] = true
	}

	w := twoTeams()
	w.machine.DiskHeldBackBytes = u64(0)
	s := w.sampler(t)
	s.src.Disk = DiskOf(data)
	s.src.Reserve = func(ctx context.Context, _ []teamkey.Key, files *disk.FileSet) (ReserveReading, error) {
		n, err := blocksOutside(ctx, data, folders, files)
		return ReserveReading{DiskBytes: &n}, err
	}
	want := blocksOf(t, data, teams)
	for range 2 {
		sample, _ := observe(t, s)
		reserve := sample.Reserve.DiskBytes
		first, second := sample.Teams[0].Slice.DiskBytes, sample.Teams[1].Slice.DiskBytes
		if reserve == nil || *reserve != want || first == nil || *first != 4096 || second == nil || *second != 8192 {
			t.Fatalf("want reserve %d and teams 4096, 8192, got %s", want, encode(t, sample))
		}
		w.step(Interval)
	}
	var events [4096]byte
	if n, err := unix.Read(fd, events[:]); !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("mount target opens: read %d bytes, %v, want no events", n, err)
	}

	view, other := filepath.Join(data, "view"), filepath.Join(data, "other")
	delete(folders, view)
	delete(folders, other)
	visible := want + blocksOf(t, view, other, filepath.Join(a, "disk"), outside)
	if got, err := blocksOutside(t.Context(), data, folders, &disk.FileSet{}); err != nil || got != visible {
		t.Fatalf("ordinary folders = %d, %v, want %d", got, err, visible)
	}
}
