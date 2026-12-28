package helper

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

func TestFreeFramesListsTheBuddyFramesUpToTheEndOfRAM(t *testing.T) {
	dir := t.TempDir()
	iomem, kpageflags := filepath.Join(dir, "iomem"), filepath.Join(dir, "kpageflags")
	// As a guest lists its memory: RAM ends at frame 20, with the kernel's
	// own parts nested under it.
	ranges := "00001000-00003fff : System RAM\n00004000-00004fff : Reserved\n00005000-00013fff : System RAM\n  00006000-00007fff : Kernel code\nfd00000000-ffffffffff : Reserved\n"
	if err := os.WriteFile(iomem, []byte(ranges), 0o600); err != nil {
		t.Fatal(err)
	}
	// The kernel's file runs past the end of RAM, to the end of its last
	// memory section.
	var flags bytes.Buffer
	for frame := range 32 {
		entry := uint64(1 << 5)
		if frame == 2 || frame == 9 || frame == 19 || frame >= 20 {
			entry |= kpfBuddy
		}
		_ = binary.Write(&flags, binary.LittleEndian, entry)
	}
	if err := os.WriteFile(kpageflags, flags.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	free, err := freeFrames(iomem, kpageflags)
	if want := []byte{1 << 2, 1 << 1, 1 << 3}; err != nil || !bytes.Equal(free, want) {
		t.Errorf("free frames = %08b, %v; want %08b", free, err, want)
	}

	if err = os.WriteFile(kpageflags, flags.Bytes()[:19*8], 0o600); err != nil {
		t.Fatal(err)
	}
	if free, err = freeFrames(iomem, kpageflags); err == nil {
		t.Errorf("free frames of a file that ends before RAM does = %08b, want an error", free)
	}
	// Without CAP_SYS_ADMIN the kernel prints every address as 0.
	if err = os.WriteFile(iomem, []byte("00000000-00000000 : System RAM\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if free, err = freeFrames(iomem, kpageflags); err == nil {
		t.Errorf("free frames without the addresses of RAM = %08b, want an error", free)
	}
}

func TestAFrameListErrorLeavesSyncSuccessful(t *testing.T) {
	svc := newService(testProcs, nil, "boot-"+t.Name(), "")
	svc.freeFrames = func() ([]byte, error) { return nil, errors.New("open /proc/kpageflags: no such file or directory") }
	reply, err := svc.Sync(t.Context(), &guestpb.SyncRequest{ReportFreeFrames: true})
	if err != nil || reply.GetFreeFramesError() != "open /proc/kpageflags: no such file or directory" || len(reply.GetFreeFrames()) != 0 {
		t.Errorf("Sync with a failing frame list = %v, %v; want success with the error in its own field", reply, err)
	}
	svc.freeFrames = func() ([]byte, error) { return []byte{0x0f}, nil }
	if reply, err = svc.Sync(t.Context(), &guestpb.SyncRequest{ReportFreeFrames: true}); err != nil || !bytes.Equal(reply.GetFreeFrames(), []byte{0x0f}) || reply.GetFreeFramesError() != "" {
		t.Errorf("Sync asked for the free frames = %v, %v", reply, err)
	}
	if reply, err = svc.Sync(t.Context(), &guestpb.SyncRequest{}); err != nil || len(reply.GetFreeFrames()) != 0 {
		t.Errorf("Sync not asked for the free frames = %v, %v; want none", reply, err)
	}
}

// A halt or pause asks for its data on disk and its page cache kept: the
// guest wakes from memory and carries on warm.
func TestSyncKeepsThePageCacheWhenAsked(t *testing.T) {
	svc := newService(testProcs, nil, "boot-"+t.Name(), "")
	drops := 0
	svc.reclaim = func() { drops++ }
	if _, err := svc.Sync(t.Context(), &guestpb.SyncRequest{KeepCache: true}); err != nil || drops != 0 {
		t.Errorf("Sync asked to keep the cache dropped it %d times, %v", drops, err)
	}
	if _, err := svc.Sync(t.Context(), &guestpb.SyncRequest{}); err != nil || drops != 1 {
		t.Errorf("Sync before a save dropped the cache %d times, %v; want once", drops, err)
	}
}

func TestTheBootCheckReadsTheKernelsOwnReportOfZeroing(t *testing.T) {
	// The first line is the pinned guest kernel's, Linux 6.18.
	for line, refused := range map[string]string{
		"[    0.500518] mem auto-init: stack:all(zero), heap alloc:on, heap free:off\n": "",
		"[    0.4] mem auto-init: stack:all(zero), heap alloc:off, heap free:off\n":     `it booted with "stack:all(zero), heap alloc:off, heap free:off"`,
		"[    0.4] Memory: 5659940K/5849468K available\n":                               `no "mem auto-init" line`,
	} {
		err := zeroesOnAlloc("[    0.000000] Linux version 6.18.63-cloudfield\n" + line + "[    0.6] SLUB: HWalign=64\n")
		if refused == "" && err != nil || refused != "" && (err == nil || !strings.Contains(err.Error(), refused)) {
			t.Errorf("boot check of %q = %v, want %q", line, err, refused)
		}
	}
}

// The list of a large guest is longer than any other reply: one bit per
// frame is over 1 MiB from 32 GiB of guest addresses on.
func TestSyncCarriesTheFreeFramesOfALargeGuest(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "vsock.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	svc := newService(testProcs, nil, "boot-"+t.Name(), "")
	// A session limit of 32 GiB: 34224 MiB of RAM, which ends 1 GiB higher.
	list := bytes.Repeat([]byte{0xa5}, 35248<<20/4096/8)
	svc.freeFrames = func() ([]byte, error) { return list, nil }
	server := newServer(svc)
	go func() { _ = server.Serve(hybridVsock{listener}) }()
	t.Cleanup(server.Stop)
	free, err := dial(t, socket).Sync(testContext(t), len(list))
	if err != nil || !bytes.Equal(free.Bits, list) {
		t.Errorf("Sync asked for %d bytes of free frames = %d bytes, %v", len(list), len(free.Bits), err)
	}
}
