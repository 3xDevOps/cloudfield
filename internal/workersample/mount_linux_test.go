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

func TestMeasurementNames(t *testing.T) {
	data := t.TempDir()
	teams := filepath.Join(data, "teams")
	team := filepath.Join(teams, teamA.String())
	dir := filepath.Join(data, "dir-\xff")
	file := filepath.Join(dir, "file-\xfe")
	diskFile := filepath.Join(team, "dir-\xfd", "disk-\xfc")
	storeFile(t, file, 4096)
	storeFile(t, diskFile, 8192)
	want := blocksOf(t, data, teams, dir, file)
	read := DiskOf(data)
	for range 2 {
		files := &disk.FileSet{}
		got, err := blocksOutside(t.Context(), data, map[string]bool{team: true}, files)
		if err != nil || got != want {
			t.Fatalf("reserve = %d, %v, want %d", got, err, want)
		}
		if n, err := read(t.Context(), teamA, files); err != nil || n != blocksOf(t, diskFile) {
			t.Fatalf("team total = %d, %v", n, err)
		}
	}
}

func TestMeasurementRootV1(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "one", "two")
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ordinary", "top", "partial", "changed", "moved"} {
		t.Run(mode, func(t *testing.T) {
			reads := 0
			stat := func(fd int, path string, flags, mask int, st *unix.Statx_t) error {
				if err := unix.Statx(fd, path, flags, mask, st); err != nil {
					return err
				}
				st.Mnt_id = 7
				if path == filepath.Dir(root) && mode != "top" {
					st.Mnt_id = 8
				}
				if path == filepath.Dir(store) && mode == "partial" {
					st.Mask &^= unix.STATX_MNT_ID
				}
				if path == "" && mode == "changed" {
					st.Mnt_id++
				}
				if path == store {
					reads++
					if reads > 1 && mode == "moved" {
						st.Ino++
					}
				}
				return nil
			}
			f, err := fileSystemRoot(store, stat)
			if f != nil {
				defer func() { _ = f.Close() }()
			}
			if mode != "ordinary" && mode != "top" {
				if err == nil {
					t.Fatal("expected incomplete reading")
				}
				return
			}
			want := root
			if mode == "top" {
				want = "/"
			}
			if err != nil || f.Name() != want {
				t.Fatalf("root = %v, %v, want %s", f, err, want)
			}
		})
	}
}

func TestMeasurementEntriesV1(t *testing.T) {
	data := t.TempDir()
	teams := filepath.Join(data, "teams")
	team := filepath.Join(teams, teamA.String())
	storeFile(t, filepath.Join(team, "disk"), 4096)
	storeFile(t, filepath.Join(team, quarantined, "old"), 8192)
	for _, dir := range []string{data, team} {
		storeFile(t, filepath.Join(dir, "view", "copy"), 16384)
		storeFile(t, filepath.Join(dir, "extra"), 8192)
	}
	base, err := os.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = base.Close() }()
	for _, result := range []error{unix.EXDEV, unix.ENOSYS, unix.EACCES} {
		for _, target := range []string{"view", "extra", quarantined, teamA.String()} {
			t.Run(result.Error()+"/"+target, func(t *testing.T) {
				open := mountOpen(func(fd int, path string, how *unix.OpenHow) (int, error) {
					if how.Resolve != unix.RESOLVE_NO_XDEV|unix.RESOLVE_NO_SYMLINKS {
						t.Fatalf("resolve = %x", how.Resolve)
					}
					if filepath.Base(path) == target {
						return -1, result
					}
					return unix.Openat2(fd, path, how)
				})
				for range 2 {
					files := &disk.FileSet{}
					got, err := open.blocksOutside(t.Context(), base, map[string]bool{team: true}, files)
					if result != unix.EXDEV {
						if !errors.Is(err, result) {
							t.Fatalf("reserve = %d, %v", got, err)
						}
					} else {
						paths := []string{data, teams}
						if target != "view" {
							paths = append(paths, filepath.Join(data, "view"), filepath.Join(data, "view", "copy"))
						}
						if target != "extra" {
							paths = append(paths, filepath.Join(data, "extra"))
						}
						if target != quarantined && target != teamA.String() {
							paths = append(paths, filepath.Join(team, quarantined, "old"))
						}
						if want := blocksOf(t, paths...); err != nil || got != want {
							t.Fatalf("reserve = %d, %v, want %d", got, err, want)
						}
					}
					got, err = open.diskOf(data)(t.Context(), teamA, files)
					if result != unix.EXDEV || target == teamA.String() {
						if err == nil {
							t.Fatalf("team = %d, want incomplete", got)
						}
					} else {
						want := uint64(4096)
						if target != "view" {
							want += 16384
						}
						if target != "extra" {
							want += 8192
						}
						if err != nil || got != want {
							t.Fatalf("team = %d, %v, want %d", got, err, want)
						}
					}
				}
			})
		}
	}
}
