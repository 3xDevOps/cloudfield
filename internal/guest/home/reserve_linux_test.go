package home

import (
	"bytes"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// TestServerLetsNoFileGrowBelowTheDiskReserve serves a home from a data
// filesystem of 100 GiB, whose automatic reserve is 5 GiB.
func TestServerLetsNoFileGrowBelowTheDiskReserve(t *testing.T) {
	for name, tc := range map[string]struct {
		minFree int64
		free    uint64
		failed  error
		want    syscall.Errno
	}{
		"below the reserve":         {free: 5<<30 - 1, want: unix.ENOSPC},
		"at the reserve":            {free: 5 << 30},
		"below --min-free-disk":     {minFree: 50 << 30, free: 40 << 30, want: unix.ENOSPC},
		"with the disk check off":   {minFree: -1},
		"with a reading that fails": {failed: fmt.Errorf("disk: statfs: %w", unix.EACCES), want: unix.EACCES},
	} {
		t.Run(name, func(t *testing.T) {
			home, mib := t.TempDir(), make([]byte, 1<<20)
			for file, data := range map[string][]byte{
				"log": []byte("hello"), "notes": []byte("hello"), "login.json": []byte("token-1"),
				"big": bytes.Repeat([]byte("a"), 3<<20), "sparse": nil,
				"state": bytes.Repeat([]byte("s"), 100), "journal": []byte("hello"), "wide": mib,
			} {
				if err := os.WriteFile(filepath.Join(home, file), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Truncate(filepath.Join(home, "sparse"), 1<<20); err != nil {
				t.Fatal(err)
			}
			s := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: home}}}, Reserve{Dir: "/data", MinFree: tc.minFree})
			t.Cleanup(s.close)
			readings, start := 0, time.Now()
			s.space.measure = func(path string) (disk.Usage, error) {
				if readings++; path != "/data" {
					t.Errorf("measured %q, want the data filesystem", path)
				}
				return disk.Usage{TotalBytes: 100 << 30, FreeBytes: tc.free}, tc.failed
			}
			ctx := t.Context()
			var ids uint64
			open := func(p string, flags int) *guestpb.HomeHandle {
				t.Helper()
				ids++
				h := handle(ids, flags)
				if r, _ := s.Open(ctx, &guestpb.HomeOpenRequest{Path: p, Handle: h, Create: flags&unix.O_CREAT != 0, Mode: 0o600}); r.GetErrno() != 0 {
					t.Fatalf("open %s = %v", p, syscall.Errno(r.GetErrno()))
				}
				return h
			}
			write := func(p string, h *guestpb.HomeHandle, off int64, data []byte) syscall.Errno {
				r, _ := s.Write(ctx, &guestpb.HomeWriteRequest{Path: p, Handle: h, Offset: off, Data: data})
				return syscall.Errno(r.GetErrno())
			}
			resize := func(p string, h *guestpb.HomeHandle, size uint64) syscall.Errno {
				r, _ := s.Setattr(ctx, &guestpb.HomeSetattrRequest{Path: p, Handle: h, Size: &size})
				return syscall.Errno(r.GetErrno())
			}
			held := func(file string) string {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(home, file))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			log, notes := open("0/log", unix.O_WRONLY|unix.O_APPEND), open("0/notes", unix.O_RDWR)
			for name, got := range map[string]syscall.Errno{
				"the first half of a 2 MiB append":       write("0/log", log, 5, mib),
				"the second half of a 2 MiB append":      write("0/log", log, 5+1<<20, mib),
				"a write past the end":                   write("0/notes", notes, 5, []byte("!")),
				"a write into a hole":                    write("0/sparse", open("0/sparse", unix.O_WRONLY), 4096, []byte("x")),
				"a write to a new file":                  write("0/new", open("0/new", unix.O_WRONLY|unix.O_CREAT), 0, []byte("x")),
				"a truncate that extends an open file":   resize("0/notes", notes, 8192),
				"a truncate that extends a file by name": resize("0/notes", nil, 8192),
			} {
				if got != tc.want {
					t.Errorf("%s = %v, want %v", name, got, tc.want)
				}
			}
			if tc.want != 0 {
				if log, notes, created := held("log"), held("notes"), held("new"); log != "hello" || notes != "hello" || created != "" {
					t.Errorf("refused writes left log %d bytes, notes %d bytes, the new file %d bytes", len(log), len(notes), len(created))
				}
			}

			if got := write("0/notes", notes, 0, []byte("HELLO")); got != 0 || held("notes")[:5] != "HELLO" {
				t.Errorf("an overwrite in place = %v, leaving %.5q", got, held("notes"))
			}
			login := open("0/login.json", unix.O_WRONLY)
			if emptied, rewritten := resize("0/login.json", login, 0), write("0/login.json", login, 0, []byte("token-2")); emptied != 0 || rewritten != 0 || held("login.json") != "token-2" {
				t.Errorf("a login emptied and written again = %v then %v, leaving %q", emptied, rewritten, held("login.json"))
			}
			if got := write("0/login.json", login, 7, mib); got != tc.want {
				t.Errorf("a write past what the file gave up = %v, want %v", got, tc.want)
			}
			if shrunk, back := resize("0/big", nil, 1<<20), write("0/big", open("0/big", unix.O_WRONLY), 1<<20, mib); shrunk != 0 || back != 0 {
				t.Errorf("a file shortened by name = %v, then written back = %v", shrunk, back)
			}
			if back, further := resize("0/big", nil, 3<<20), resize("0/big", nil, 4<<20); back != 0 || further != tc.want {
				t.Errorf("a shortened file lengthened to what it held = %v, and past it = %v, want %v", back, further, tc.want)
			}

			var one unix.Stat_t
			if err := unix.Stat(filepath.Join(home, "state"), &one); err != nil {
				t.Fatal(err)
			}
			state := open("0/state", unix.O_WRONLY)
			for range 600 {
				if emptied, rewritten := resize("0/state", nil, 0), write("0/state", state, 0, mib[:100]); emptied != 0 || rewritten != 0 {
					t.Fatalf("a small file emptied and written again = %v then %v", emptied, rewritten)
				}
			}
			var truncates sync.WaitGroup
			emptied := make([]syscall.Errno, 64)
			for i := range emptied {
				truncates.Go(func() { emptied[i] = resize("0/wide", nil, 0) })
			}
			truncates.Wait()
			if got := write("0/wide", open("0/wide", unix.O_WRONLY), 0, mib); got != 0 || slices.Max(emptied) != 0 {
				t.Errorf("a file emptied 64 times at once = %v, written again = %v", slices.Max(emptied), got)
			}
			if got := write("0/state", state, one.Blocks*512-1, []byte("x")); got != 0 {
				t.Errorf("the last byte of the space a file written again 600 times held = %v", got)
			}
			journal, sparse := open("0/journal", unix.O_WRONLY|unix.O_APPEND), open("0/sparse", unix.O_WRONLY)
			for name, got := range map[string]syscall.Errno{
				"the first half of a 2 MiB append after 600 rewrites":       write("0/journal", journal, 5, mib),
				"the second half of a 2 MiB append after 600 rewrites":      write("0/journal", journal, 5+1<<20, mib),
				"a write past what a file emptied 64 times at once held":    write("0/wide", open("0/wide", unix.O_WRONLY), 1<<20, mib),
				"a byte past the space a file written again 600 times held": write("0/state", state, one.Blocks*512, []byte("x")),
			} {
				if got != tc.want {
					t.Errorf("%s = %v, want %v", name, got, tc.want)
				}
			}
			for off := int64(0); off < 64<<12; off += 4096 {
				if got := write("0/sparse", sparse, off, []byte("x")); got != tc.want {
					t.Fatalf("one byte into the hole at %d = %v, want %v", off, got, tc.want)
				}
			}
			for name, errno := range map[string]int32{
				"a rename": func() int32 {
					r, _ := s.Rename(ctx, &guestpb.HomeRenameRequest{Path: "0/log", NewPath: "0/log.1"})
					return r.GetErrno()
				}(),
				"a new directory": func() int32 {
					r, _ := s.Mknod(ctx, &guestpb.HomeMknodRequest{Path: "0/dir", Mode: unix.S_IFDIR | 0o755})
					return r.GetErrno()
				}(),
				"a delete": func() int32 {
					r, _ := s.Remove(ctx, &guestpb.HomeRemoveRequest{Path: "0/big"})
					return r.GetErrno()
				}(),
			} {
				if errno != 0 {
					t.Errorf("%s = %v", name, syscall.Errno(errno))
				}
			}
			if most := 1 + int(time.Since(start)/spaceAge); readings > most || (readings == 0) != (tc.minFree < 0) {
				t.Errorf("the data filesystem was measured %d times in %s", readings, time.Since(start))
			}
		})
	}
}

// TestServeMeasuresTheFilesystemOfItsReserve asks for a reserve no
// filesystem has free, so a reading of the real one refuses, and the guest's
// df shows why.
func TestServeMeasuresTheFilesystemOfItsReserve(t *testing.T) {
	dir := t.TempDir()
	l, err := net.Listen("unix", filepath.Join(dir, "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: dir}}}
	go func() { _ = Serve(l, cfg, Reserve{Dir: dir, MinFree: math.MaxInt64}, "") }()
	t.Cleanup(func() { _ = l.Close() })
	conn, err := grpc.NewClient("unix://"+l.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	api, h := guestpb.NewHomeClient(conn), handle(1, unix.O_WRONLY)
	if r, openErr := api.Open(t.Context(), &guestpb.HomeOpenRequest{Path: "0/new", Handle: h, Create: true, Mode: 0o600}); openErr != nil || r.GetErrno() != 0 {
		t.Fatalf("create = %+v, %v", r, openErr)
	}
	r, err := api.Write(t.Context(), &guestpb.HomeWriteRequest{Path: "0/new", Handle: h, Data: []byte("x")})
	if err != nil || syscall.Errno(r.GetErrno()) != unix.ENOSPC {
		t.Errorf("a write to a new file on a filesystem below its reserve = %+v, %v; want ENOSPC", r, err)
	}
	if fs, err := api.Statfs(t.Context(), &guestpb.HomeNodeRequest{Path: "0"}); err != nil || fs.GetErrno() != 0 || fs.GetBavail() != 0 || fs.GetBlocks() == 0 {
		t.Errorf("statfs of a filesystem below its reserve = %+v, %v; want no blocks available", fs, err)
	}

	var real unix.Statfs_t
	if err := unix.Statfs(dir, &real); err != nil {
		t.Fatal(err)
	}
	for name, reserve := range map[string]Reserve{
		"with the disk check off":        {Dir: dir, MinFree: -1},
		"for a share off the filesystem": {Dir: "/proc", MinFree: math.MaxInt64},
	} {
		s := newServer(cfg, reserve)
		t.Cleanup(s.close)
		if fs, _ := s.Statfs(t.Context(), &guestpb.HomeNodeRequest{Path: "0"}); fs.GetErrno() != 0 || fs.GetBavail() == 0 && real.Bavail != 0 {
			t.Errorf("statfs %s = %+v on a filesystem with %d blocks available", name, fs, real.Bavail)
		}
	}
}
