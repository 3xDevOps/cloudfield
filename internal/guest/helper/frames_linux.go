package helper

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	frameSize = 4096
	// kpfBuddy is the bit of a /proc/kpageflags entry that says the page
	// allocator holds the frame free (KPF_BUDDY).
	kpfBuddy = 1 << 10
)

// freeFrames returns one bit per page frame, from frame 0 to the end of the
// last range of RAM iomem lists, set where kpageflags says the page
// allocator holds the frame free. kpageflags itself runs on to the end of
// the kernel's last memory section, so its own length says nothing.
func freeFrames(iomem, kpageflags string) ([]byte, error) {
	ranges, err := os.ReadFile(iomem)
	if err != nil {
		return nil, err
	}
	var frames uint64
	for line := range strings.SplitSeq(string(ranges), "\n") {
		var from, to uint64
		if _, scanErr := fmt.Sscanf(line, "%x-%x : System RAM", &from, &to); scanErr == nil {
			frames = max(frames, (to+1)/frameSize)
		}
	}
	if frames == 0 {
		return nil, fmt.Errorf("%s lists no System RAM; without CAP_SYS_ADMIN every range reads as 0", iomem)
	}
	f, err := os.Open(kpageflags)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 1<<20)
	free := make([]byte, (frames+7)/8)
	var entry [8]byte
	for frame := range frames {
		if _, err = io.ReadFull(r, entry[:]); err != nil {
			return nil, fmt.Errorf("%s: frame %d of %d: %w", kpageflags, frame, frames, err)
		}
		if binary.LittleEndian.Uint64(entry[:])&kpfBuddy != 0 {
			free[frame/8] |= 1 << (frame % 8)
		}
	}
	return free, nil
}

// checkSaveKernel reports a kernel the host cannot save a woken guest of.
// The host punches the frames freeFrames lists out of the file the guest's
// memory is mapped from, which is safe only while the kernel zeroes every
// page it hands out and can list its free frames.
func checkSaveKernel() error {
	size, err := unix.Klogctl(unix.SYSLOG_ACTION_SIZE_BUFFER, nil)
	if err != nil {
		return fmt.Errorf("read the kernel log: %w", err)
	}
	log := make([]byte, size)
	n, err := unix.Klogctl(unix.SYSLOG_ACTION_READ_ALL, log)
	if err != nil {
		return fmt.Errorf("read the kernel log: %w", err)
	}
	if err = zeroesOnAlloc(string(log[:n])); err != nil {
		return err
	}
	f, err := os.Open("/proc/kpageflags")
	if err == nil {
		_, err = io.ReadFull(f, make([]byte, 8))
		_ = f.Close()
	}
	if err != nil {
		return fmt.Errorf("the guest kernel cannot list its free page frames (CONFIG_PROC_PAGE_MONITOR): %w", err)
	}
	return nil
}

// zeroesOnAlloc reads the kernel's own boot report of whether it zeroes
// memory as it hands it out, which covers CONFIG_INIT_ON_ALLOC_DEFAULT_ON,
// init_on_alloc= and page poisoning alike:
//
//	mem auto-init: stack:all(zero), heap alloc:on, heap free:off
func zeroesOnAlloc(log string) error {
	_, report, found := strings.Cut(log, "mem auto-init: ")
	if !found {
		return errors.New("the guest kernel's log has no \"mem auto-init\" line, so it does not say that it zeroes the memory it hands out")
	}
	report, _, _ = strings.Cut(report, "\n")
	if !strings.Contains(report, "heap alloc:on") {
		return fmt.Errorf("the guest kernel must zero the memory it hands out (CONFIG_INIT_ON_ALLOC_DEFAULT_ON=y or init_on_alloc=1); it booted with %q", report)
	}
	return nil
}
