package helper

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A checkout's disk is built on the host, so in the VM no file is the one
// the checkout's index recorded: git reads each to compare its content. A
// staging for a commit pays that once, not at every save of the session.
func TestStagingForACommitReadsAnUnchangedFileOnce(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	readme := filepath.Join(p.checkout, "README")
	// Older than the index, or git reads the file again for that alone.
	moved := time.Now().Add(-time.Hour)
	if err := os.Chtimes(readme, moved, moved); err != nil {
		t.Fatal(err)
	}
	seal := func() {
		t.Helper()
		if sealed, err := p.host.SealCheckout(ctx, testRun); err != nil || !sealed {
			t.Fatalf("seal of an untouched checkout = %v, %v", sealed, err)
		}
	}
	seal()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if _, err = unix.InotifyAddWatch(fd, readme, unix.IN_OPEN); err != nil {
		t.Fatal(err)
	}
	seal()
	if n, readErr := unix.Read(fd, make([]byte, unix.SizeofInotifyEvent)); !errors.Is(readErr, unix.EAGAIN) {
		t.Fatalf("the second staging opened the unchanged README (read %d, %v); want only its first", n, readErr)
	}
}
