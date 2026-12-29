package vmimage

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
)

// confineWith replaces the unit qemu-img runs in for one test.
func confineWith(t *testing.T, f func(ctx context.Context, unit string, properties []string, argv ...string) error) {
	t.Helper()
	old := runConfined
	runConfined = f
	t.Cleanup(func() { runConfined = old })
}

// unconfined runs the command as the test's user, for hosts where a test
// cannot start a unit, and keeps the properties the unit would have had.
func unconfined(properties *[]string) func(context.Context, string, []string, ...string) error {
	return func(ctx context.Context, _ string, p []string, argv ...string) error {
		*properties = p
		for _, prop := range p {
			if files, ok := strings.CutPrefix(prop, "BindPaths="); ok {
				for _, bind := range strings.Fields(files) {
					src, dst, _ := strings.Cut(bind, ":")
					argv[len(argv)-1] = strings.ReplaceAll(argv[len(argv)-1], dst, src)
				}
			}
		}
		return run(ctx, argv[0], argv[1:]...)
	}
}

// writtenCheckoutDisk makes a checkout disk holding one file and one
// block written after it was created, and returns its path and base ID.
func writtenCheckoutDisk(t *testing.T, s *Store) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "disk.qcow2")
	fill := func(_ context.Context, dir string) error {
		return os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644)
	}
	base, err := s.NewCheckoutDisk(t.Context(), "k", 64<<20, noNeed, fill, path)
	if err != nil {
		t.Fatal(err)
	}
	if out, ioErr := exec.Command("qemu-io", "-f", "qcow2", "-c", "write -P 0xab 32M 4k", path).CombinedOutput(); ioErr != nil {
		t.Fatalf("qemu-io: %v: %s", ioErr, out)
	}
	return path, base
}

// sources is the digest of a disk and of its base link.
func sources(t *testing.T, path, base string) [2]string {
	t.Helper()
	var got [2]string
	for i, file := range []string{path, RootPin(path, base)} {
		sum, err := fileDigest(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		got[i] = sum
	}
	return got
}

func scratchLeft(t *testing.T, s *Store) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(s.tmpDir(), "flatten-*"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

// A flattened disk is one raw image holding the base and what was written
// over it, and a disk restored from it reads the same bytes; the disk it
// was made of and that disk's base are as they were.
func TestACheckoutDiskFlattensToOneImageAndRestoresFromIt(t *testing.T) {
	needTools(t, "mkfs.ext4", "qemu-img", "qemu-io", "debugfs")
	s := openStore(t, nil)
	ctx := t.Context()
	path, base := writtenCheckoutDisk(t, s)
	before := sources(t, path, base)
	var properties []string
	confineWith(t, unconfined(&properties))

	dst := filepath.Join(t.TempDir(), "flat.raw")
	digest, size, err := s.FlattenCheckoutDisk(ctx, path, base, dst)
	if err != nil {
		t.Fatal(err)
	}
	if after := sources(t, path, base); after != before {
		t.Fatalf("the disk or its base changed: %v, was %v", after, before)
	}
	info, err := os.Stat(dst)
	if err != nil || info.Size() != 64<<20 || size != info.Size() || info.Mode().Perm() != 0o600 {
		t.Fatalf("image %v of %d bytes, %v", info, size, err)
	}
	if sum, sumErr := fileDigest(t.Context(), dst); sumErr != nil || sum != digest {
		t.Fatalf("digest %s, the image's is %s, %v", digest, sum, sumErr)
	}
	image, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if block := image[32<<20 : 32<<20+4096]; !bytes.Equal(block, bytes.Repeat([]byte{0xab}, len(block))) {
		t.Fatal("the image lacks the block written over the base")
	}
	if !strings.Contains(debugfs(t, dst, "cat /f"), "x") {
		t.Fatal("the image lacks the base's file")
	}
	if left := scratchLeft(t, s); len(left) != 0 {
		t.Fatalf("scratch left behind: %v", left)
	}

	i := slices.IndexFunc(properties, func(p string) bool { return strings.HasPrefix(p, "BindPaths=") })
	if i < 0 {
		t.Fatalf("no writable paths in %v", properties)
	}
	bound := strings.Fields(strings.TrimPrefix(properties[i], "BindPaths="))
	for j, bind := range bound {
		bound[j], _, _ = strings.Cut(bind, ":")
	}
	if len(bound) != 2 || filepath.Dir(bound[0]) != filepath.Dir(bound[1]) || filepath.Dir(filepath.Dir(bound[0])) != s.tmpDir() {
		t.Fatalf("the unit writes %v, want two files of one scratch directory of the store", bound)
	}
	for _, want := range []string{"ProtectSystem=strict", "DynamicUser=yes", "PrivateNetwork=yes", "PrivateDevices=yes", "CapabilityBoundingSet=", "NoNewPrivileges=yes"} {
		if !slices.Contains(properties, want) {
			t.Errorf("the unit lacks %s", want)
		}
	}

	restored := filepath.Join(t.TempDir(), "disk.qcow2")
	parked, err := s.RestoreCheckoutDisk(ctx, dst, digest, restored)
	if err != nil {
		t.Fatal(err)
	}
	if parked != "parked:"+digest {
		t.Fatalf("base %q", parked)
	}
	if pin, statErr := os.Stat(RootPin(restored, parked)); statErr != nil || pin.Mode().Perm() != 0o444 {
		t.Fatalf("base link %v, %v", pin, statErr)
	}
	again, _, err := s.FlattenCheckoutDisk(ctx, restored, parked, filepath.Join(t.TempDir(), "again.raw"))
	if err != nil || again != digest {
		t.Fatalf("the restored disk reads as %s, want %s, %v", again, digest, err)
	}

	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	blocks, err := artifact.FileBlocks(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	restored = filepath.Join(t.TempDir(), "disk.qcow2")
	if parked, err = s.RestoreCheckoutDisk(ctx, dst, artifact.BlocksName(blocks), restored); err != nil {
		t.Fatal(err)
	}
	if again, _, err = s.FlattenCheckoutDisk(ctx, restored, parked, filepath.Join(t.TempDir(), "again.raw")); err != nil || again != digest {
		t.Fatalf("the disk restored by its blocks reads as %s, want %s, %v", again, digest, err)
	}
}

// Every refusal leaves no image, the disk and its base as they were and no
// scratch copy; none falls back to running qemu-img unconfined.
func TestAFlattenThatCannotBeTrustedLeavesNothing(t *testing.T) {
	needTools(t, "mkfs.ext4", "qemu-img", "qemu-io")
	second := func(t *testing.T, path string) {
		if err := os.WriteFile(path+".other.base", nil, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	raw := func(properties []string) string {
		for _, prop := range properties {
			if files, ok := strings.CutPrefix(prop, "BindPaths="); ok {
				path, _, _ := strings.Cut(files, ":")
				return path
			}
		}
		t.Fatal("missing scratch files")
		return ""
	}
	for _, tc := range []struct {
		name    string
		base    string
		arrange func(t *testing.T, path string)
		unit    func(ctx context.Context, unit string, properties []string, argv ...string) error
		ran     bool
		want    string
	}{
		{name: "no unit", unit: func(context.Context, string, []string, ...string) error { return ErrNoSandbox }, ran: true, want: ErrNoSandbox.Error()},
		{name: "a failed unit", unit: func(context.Context, string, []string, ...string) error { return errors.New("exit status 1") }, ran: true, want: "exit status 1"},
		{name: "a second base link", arrange: second, want: "second base link"},
		{name: "a base that was not recorded", base: "prepared:other", want: "no such file"},
		{name: "a replaced image", ran: true, want: "did not leave the raw image", unit: func(_ context.Context, _ string, properties []string, _ ...string) error {
			if err := os.Remove(raw(properties)); err != nil {
				return err
			}
			return os.WriteFile(raw(properties), make([]byte, 64<<20), 0o600)
		}},
		{name: "a resized image", ran: true, want: "did not leave the raw image", unit: func(_ context.Context, _ string, properties []string, _ ...string) error {
			return os.Truncate(raw(properties), 1<<20)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openStore(t, nil)
			path, base := writtenCheckoutDisk(t, s)
			if tc.arrange != nil {
				tc.arrange(t, path)
			}
			before := sources(t, path, base)
			ran := false
			confineWith(t, func(ctx context.Context, unit string, properties []string, argv ...string) error {
				ran = true
				return tc.unit(ctx, unit, properties, argv...)
			})
			dst := filepath.Join(t.TempDir(), "flat.raw")
			_, _, err := s.FlattenCheckoutDisk(t.Context(), path, cmp.Or(tc.base, base), dst)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
			if ran != tc.ran {
				t.Fatalf("the unit ran: %v, want %v", ran, tc.ran)
			}
			if _, statErr := os.Lstat(dst); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("an image was left: %v", statErr)
			}
			if after := sources(t, path, base); after != before {
				t.Fatalf("the disk or its base changed: %v, was %v", after, before)
			}
			if left := scratchLeft(t, s); len(left) != 0 {
				t.Fatalf("scratch left behind: %v", left)
			}
		})
	}
}

func TestAFlattenNeverReplacesAFile(t *testing.T) {
	needTools(t, "mkfs.ext4", "qemu-img", "qemu-io")
	s := openStore(t, nil)
	path, base := writtenCheckoutDisk(t, s)
	confineWith(t, func(context.Context, string, []string, ...string) error {
		t.Error("the unit ran")
		return nil
	})
	dst := filepath.Join(t.TempDir(), "flat.raw")
	if err := os.WriteFile(dst, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.FlattenCheckoutDisk(t.Context(), path, base, dst); err == nil {
		t.Fatal("flattened over a file")
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "kept" {
		t.Fatalf("the file is now %q, %v", got, err)
	}
}

// An image that is not the one named, or a disk already there, restores
// nothing: no disk and no base link appear, and what was there stays.
func TestARestoreOfAnUnverifiedImageLeavesNothing(t *testing.T) {
	needTools(t, "qemu-img")
	s := openStore(t, nil)
	raw := filepath.Join(t.TempDir(), "flat.raw")
	if err := os.WriteFile(raw, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	digest, err := fileDigest(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("0", 64)
	for _, tc := range []struct{ name, digest, want string }{
		{"another image's digest", other, "the image's SHA-256 is " + digest},
		{"no digest", "", "is not a SHA-256"},
		{"a short digest", digest[:40], "is not a SHA-256"},
		{"other blocks", artifact.BlocksName(artifact.Digest{1}), "not of the blocks"},
		{"an upper-case digest", strings.ToUpper(digest), "the image's SHA-256 is " + digest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			_, err := s.RestoreCheckoutDisk(t.Context(), raw, tc.digest, filepath.Join(dir, "disk.qcow2"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Fatalf("left %v beside the disk", left)
			}
		})
	}
	t.Run("a disk already there", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "disk.qcow2")
		if err := os.WriteFile(path, []byte("kept"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RestoreCheckoutDisk(t.Context(), raw, digest, path); err == nil {
			t.Fatal("restored over a disk")
		}
		if got, _ := os.ReadFile(path); string(got) != "kept" {
			t.Fatalf("the disk is now %q", got)
		}
		if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
			t.Fatalf("left %v beside the disk", left)
		}
	})
	if got, sumErr := fileDigest(t.Context(), raw); sumErr != nil || got != digest {
		t.Fatalf("the image changed: %s, %v", got, sumErr)
	}
}

// needUnits skips a test that starts systemd units where it cannot.
func needUnits(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/run/systemd/system"); err != nil || os.Geteuid() != 0 {
		t.Skip("needs root and systemd to start a unit")
	}
	needTools(t, "systemd-run", "systemctl")
}

// The real unit: qemu-img flattens inside it, and a command in it sees and
// writes its two files and nothing else of the store, the checkout or the
// host's homes and state.
func TestTheFlattenUnitReachesOnlyItsTwoFiles(t *testing.T) {
	needUnits(t)
	needTools(t, "mkfs.ext4", "qemu-img", "qemu-io")
	s := openStore(t, nil)
	ctx := t.Context()
	path, base := writtenCheckoutDisk(t, s)
	before := sources(t, path, base)
	dst := filepath.Join(t.TempDir(), "flat.raw")
	if _, size, err := s.FlattenCheckoutDisk(ctx, path, base, dst); err != nil || size != 64<<20 {
		t.Fatalf("flatten in the unit: %d bytes, %v", size, err)
	}
	if after := sources(t, path, base); after != before {
		t.Fatalf("the disk or its base changed: %v, was %v", after, before)
	}

	work, err := os.MkdirTemp(s.tmpDir(), "flatten-")
	if err != nil {
		t.Fatal(err)
	}
	one, two, beside := filepath.Join(work, "one"), filepath.Join(work, "two"), filepath.Join(work, "beside")
	for _, file := range []string{one, two, beside} {
		if err = os.WriteFile(file, nil, 0o666); err != nil {
			t.Fatal(err)
		}
		if err = os.Chmod(file, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	probe := `set -e
echo a >> "$1"; echo b >> "$2"
for hidden in "$3" "$4" "$5" /etc/passwd /run/systemd/system; do
	if [ -e "$hidden" ]; then echo "sees $hidden" >&2; exit 1; fi
done
for dir in /root /home /var/lib; do
	if [ -r "$dir" ] && [ -n "$(ls -A "$dir")" ]; then echo "sees data under $dir" >&2; exit 1; fi
done
if ( : > "$6" ) 2>/dev/null; then echo "wrote beside its files" >&2; exit 1; fi
if [ "$(id -u)" = 0 ]; then echo "runs as root" >&2; exit 1; fi`
	if err = runConfined(ctx, "cloudfield-flatten-test-probe.service", flattenSandbox(one, two), "/bin/sh", "-c", probe, "sh",
		"/disk.raw", "/top.qcow2", beside, path, RootPin(path, base), "/new"); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{one, two} {
		if got, readErr := os.ReadFile(file); readErr != nil || len(got) == 0 {
			t.Fatalf("the unit did not write %s: %v", file, readErr)
		}
	}
}

// A cancelled flatten does not leave its unit running.
func TestACancelledFlattenStopsItsUnit(t *testing.T) {
	needUnits(t)
	work := t.TempDir()
	file := filepath.Join(work, "f")
	if err := os.WriteFile(file, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o666); err != nil {
		t.Fatal(err)
	}
	const unit = "cloudfield-flatten-test-cancel.service"
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runConfined(ctx, unit, flattenSandbox(file, file), "/bin/sh", "-ec", `echo started >> /disk.raw; exec sleep 600`)
	}()
	for {
		if got, _ := os.ReadFile(file); len(got) != 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("the unit ended early: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("a cancelled unit reported success")
	}
	if out, err := exec.Command("systemctl", "is-active", unit).CombinedOutput(); err == nil {
		t.Fatalf("the unit still runs: %s", out)
	}
}

func TestFlatteningForReleaseUsesTheSaveBand(t *testing.T) {
	needTools(t, "mkfs.ext4", "qemu-img", "qemu-io")
	s, free := bandStore(t)
	free.Store(30 << 30)
	path, base := writtenCheckoutDisk(t, s)
	before := sources(t, path, base)
	var properties []string
	confineWith(t, unconfined(&properties))
	dst := filepath.Join(t.TempDir(), "flat.raw")
	free.Store(5 << 30)
	if _, _, err := s.FlattenCheckoutDisk(t.Context(), path, base, dst); err == nil {
		t.Fatal("flattened at the reserve")
	}
	if after := sources(t, path, base); after != before {
		t.Fatal("a refused save changed the source")
	}
	free.Store(6 << 30)
	if _, _, err := s.FlattenCheckoutDisk(t.Context(), path, base, dst); err != nil {
		t.Fatalf("flatten above the reserve: %v", err)
	}
}

func TestCheckoutImageDigestHonorsCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(path, []byte("image"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := fileDigest(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled image verification: %v", err)
	}
}
