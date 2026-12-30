package workerdisks

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
)

func environmentImage(s string) Image {
	return Image{Data: strings.NewReader(s), Size: int64(len(s)), Digest: sha256.Sum256([]byte(s))}
}

func TestEnvironmentFollowsOnlyItsCreate(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	p := New(dir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	b := stagedBinding(t, dir, teamA, 2)
	digest := fmt.Sprintf("%x", environmentImage("base").Digest)
	stage := func(b hostvm.Binding) error {
		return p.StageEnvironment(ctx, b, "member", 3, environmentImage("base"), environmentImage("program"))
	}
	if err := stage(b); err == nil {
		t.Fatal("staged before checkout")
	}
	if err := p.Prepare(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := stage(b); err != nil {
		t.Fatal(err)
	}
	first, second, err := p.Environment(ctx, b, digest)
	if err != nil {
		t.Fatal(err)
	}
	before := mustStat(t, first)
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	p = New(dir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	reads, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(reads) })
	for _, path := range []string{first, second} {
		if _, err = unix.InotifyAddWatch(reads, path, unix.IN_ACCESS); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err = p.Environment(ctx, b, digest); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	if n, readErr := unix.Read(reads, buf); !errors.Is(readErr, unix.EAGAIN) {
		t.Fatalf("create read a disk after restart: %d event bytes, %v", n, readErr)
	}
	if err = stage(b); err != nil {
		t.Fatal(err)
	}
	if n, readErr := unix.Read(reads, buf); readErr != nil || n != 2*unix.SizeofInotifyEvent {
		t.Fatalf("expected one read event per replayed disk: %d event bytes, %v", n, readErr)
	}
	if !os.SameFile(before, mustStat(t, first)) {
		t.Fatal("retry replaced the original disk")
	}
	for _, change := range []func(*hostvm.Binding){
		func(x *hostvm.Binding) { x.Team = teamB },
		func(x *hostvm.Binding) { x.Run = "run-2" },
		func(x *hostvm.Binding) { x.Generation++ },
		func(x *hostvm.Binding) { x.Create = "other" },
		func(x *hostvm.Binding) {
			x.Checkout = proto.CloneOf(b.Checkout)
			x.Checkout.Branch = "other"
		},
	} {
		other := b
		change(&other)
		if err = stage(other); err == nil {
			t.Fatalf("staged for a different create: %+v", other)
		}
		if _, _, err = p.Environment(ctx, other, digest); err == nil {
			t.Fatalf("returned disks to a different create: %+v", other)
		}
	}
	for _, change := range []struct {
		member        string
		version       uint64
		base, program string
	}{
		{"other", 3, "base", "program"},
		{"member", 4, "base", "program"},
		{"member", 3, "next", "program"},
		{"member", 3, "base", "changed"},
	} {
		if err = p.StageEnvironment(ctx, b, change.member, change.version, environmentImage(change.base), environmentImage(change.program)); err == nil {
			t.Fatalf("replaced the selection with %+v", change)
		}
	}
	if _, _, err = p.Environment(ctx, b, markA+markA); err == nil {
		t.Fatal("returned disks for another base digest")
	}
	base, program, err := p.Environment(ctx, b, digest)
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{base: "base", program: "program"} {
		data, readErr := os.ReadFile(file)
		if readErr != nil || string(data) != want {
			t.Fatalf("read %s: %q, %v", file, data, readErr)
		}
	}
	if err = os.Chtimes(program, time.Time{}, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = p.Environment(ctx, b, digest); err == nil {
		t.Fatal("accepted a disk whose metadata changed")
	}
	if err = p.Discard(ctx, b); err != nil || present(t, base) || present(t, program) {
		t.Fatalf("discard left the environment: %v", err)
	}
	b.Generation++
	if err = p.Prepare(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, _, err = p.Environment(ctx, b, digest); err == nil {
		t.Fatal("reused a prior generation's environment")
	}
}

func TestEnvironmentRequiresBothVerifiedDisks(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	p := New(dir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	b := stagedBinding(t, dir, teamA, 2)
	if err := p.Prepare(ctx, b); err != nil {
		t.Fatal(err)
	}
	bound, err := p.Bound(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	stage := func(program Image) error {
		return p.StageEnvironment(ctx, b, "member", 3, environmentImage("base"), program)
	}
	for _, damage := range []func(*Image){
		func(i *Image) { i.Size++ },
		func(i *Image) { i.Size-- },
		func(i *Image) { i.Digest[0]++ },
		func(i *Image) { i.File = "../program" },
		func(i *Image) { i.Blocks = true },
	} {
		image := environmentImage("program")
		damage(&image)
		if err = stage(image); err == nil {
			t.Fatal("staged an invalid program")
		}
		if entries, readErr := os.ReadDir(bound.State); readErr != nil || len(entries) != 0 {
			t.Fatalf("failed stage left %v, %v", entries, readErr)
		}
	}
	if err = stage(environmentImage("program")); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", environmentImage("base").Digest)
	base, program, err := p.Environment(ctx, b, digest)
	if err != nil {
		t.Fatal(err)
	}
	refused := func() {
		t.Helper()
		if a, z, lookupErr := p.Environment(ctx, b, digest); lookupErr == nil || a != "" || z != "" {
			t.Fatalf("unverified disks: %q, %q, %v", a, z, lookupErr)
		}
		if stage(environmentImage("program")) == nil {
			t.Fatal("a retry accepted or replaced damaged disks")
		}
	}
	parent := filepath.Dir(base)
	for path, replacement := range map[string]string{base: "swap", program: "changed"} {
		if err = os.Rename(path, path+".saved"); err != nil {
			t.Fatal(err)
		}
		refused()
		if err = os.Symlink(path+".saved", path); err != nil {
			t.Fatal(err)
		}
		refused()
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte(replacement), 0o400); err != nil {
			t.Fatal(err)
		}
		refused()
		// Renaming a file back would leave it with a different ctime.
		if err = os.RemoveAll(parent); err != nil {
			t.Fatal(err)
		}
		if err = stage(environmentImage("program")); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Rename(parent, parent+".saved"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(parent+".saved", parent); err != nil {
		t.Fatal(err)
	}
	refused()
}

func TestEnvironmentTransferUsesTeamScratch(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	p := New(dir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	b := stagedBinding(t, dir, teamA, 2)
	if err := p.Prepare(ctx, b); err != nil {
		t.Fatal(err)
	}
	cut := newCutImage()
	ended := make(chan struct{})
	var err error
	go func() {
		defer close(ended)
		err = p.StageEnvironment(ctx, b, "member", 3, environmentImage("base"), cut.image())
	}()
	t.Cleanup(func() {
		cut.halt()
		<-ended
	})
	select {
	case <-cut.begun:
	case <-ended:
		t.Fatalf("transfer stopped before the program disk: %v", err)
	}
	root := filepath.Join(dir, "teams", teamA.String(), "disks")
	state := filepath.Join(root, "state")
	entries, readErr := os.ReadDir(state)
	if readErr != nil || len(entries) != 2 || !regexp.MustCompile(`^\.environment-[0-9]+$`).MatchString(entries[0].Name()) {
		t.Fatalf("expected one partial transfer beside the session, got %v, %v", entries, readErr)
	}
	tmp := filepath.Join(state, entries[0].Name())
	if !present(t, filepath.Join(tmp, "base.raw")) || present(t, filepath.Join(statePath(root, b.Run, b.Generation), "environment")) {
		t.Fatal("the first disk must stay in scratch until both are ready")
	}
	cut.halt()
	<-ended
	if err == nil || present(t, tmp) {
		t.Fatalf("interrupted transfer did not fail cleanly: %v", err)
	}
}
