package vmimage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

// parkedPrefix starts the ID of a base RestoreCheckoutDisk made of a raw
// image, followed by the image's SHA-256.
const parkedPrefix = "parked:"

// ErrNoSandbox reports a host where qemu-img cannot run confined. Nothing
// runs it unconfined instead.
var ErrNoSandbox = errors.New("this host cannot run qemu-img in a confined systemd unit")

// checkoutBacking returns the base link beside the qcow2 disk at path that
// the disk was created over, given the ID of that base as the server
// recorded it: path.<id>.base (RootPin). It never reads the disk's header,
// which a guest could have written, and refuses a disk with any other base
// link beside it rather than choose one.
func checkoutBacking(path, id string) (string, error) {
	want := RootPin(path, id)
	info, err := os.Lstat(want)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", want)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	prefix := filepath.Base(path) + "."
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".base") && e.Name() != filepath.Base(want) {
			return "", fmt.Errorf("%s is a second base link beside the disk, and only %s was recorded", e.Name(), filepath.Base(want))
		}
	}
	return want, nil
}

// runConfined runs argv to its end in a transient systemd unit named unit
// with properties. A cancelled ctx stops the unit before this returns.
// Tests replace it.
var runConfined = func(ctx context.Context, unit string, properties []string, argv ...string) error {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return fmt.Errorf("%w: %w", ErrNoSandbox, err)
	}
	systemdRun, err := exec.LookPath("systemd-run")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoSandbox, err)
	}
	root, err := os.MkdirTemp("", "flatten-root-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(root) }()
	if err = os.Chmod(root, 0o755); err != nil {
		return err
	}
	args := []string{"--property=RootDirectory=" + root, "--unit=" + unit, "--wait", "--collect", "--quiet", "--pipe"}
	for _, p := range properties {
		args = append(args, "--property="+p)
	}
	cmd := exec.CommandContext(ctx, systemdRun, append(append(args, "--"), argv...)...)
	// The unit inherits the pipes and may outlive a cancelled systemd-run.
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		err = fmt.Errorf("%s: %w: %s", unit, err, strings.TrimSpace(string(out)))
	}
	if err != nil && ctx.Err() != nil {
		// Killing systemd-run leaves the unit it started running.
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		err = errors.Join(err, run(stop, "systemctl", "stop", unit))
	}
	return err
}

// flattenSandbox confines the unit qemu-img runs in: a user no file
// belongs to, no network, no device, no capability and no privilege to
// gain. Its root is an empty filesystem holding only the system's programs
// and libraries, read-only, and files, the two it works on: no data
// directory, home, credential or other disk is there to open.
func flattenSandbox(raw, top string) []string {
	return []string{
		"DynamicUser=yes", "NoNewPrivileges=yes", "CapabilityBoundingSet=", "AmbientCapabilities=",
		"PrivateNetwork=yes", "IPAddressDeny=any",
		"PrivateDevices=yes", "DevicePolicy=closed", "PrivateIPC=yes",
		"ProtectSystem=strict", "MountAPIVFS=yes", "ProtectProc=invisible", "ProcSubset=pid",
		"BindReadOnlyPaths=-/usr -/bin -/lib -/lib64 -/etc/ld.so.cache",
		"BindPaths=" + raw + ":/disk.raw " + top + ":/top.qcow2",
		"ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes",
		"ProtectControlGroups=yes", "ProtectClock=yes", "ProtectHostname=yes",
		"RestrictNamespaces=yes", "RestrictSUIDSGID=yes", "RestrictRealtime=yes", "LockPersonality=yes",
		"SystemCallArchitectures=native", "SystemCallFilter=@system-service", "SystemCallFilter=~@network-io", "SystemCallErrorNumber=EPERM",
		"UMask=0077",
	}
}

// FlattenCheckoutDisk writes to dst, which must not exist and must be on
// the store's filesystem, one raw image of the qcow2 checkout disk at path
// as read over the base it was created over, whose ID the caller recorded
// then, and returns the SHA-256 of all the image's bytes and its size. No
// VM may be using the disk. The disk and its base are neither written nor
// opened by qemu-img: each is copied into a new directory of the store
// that only this call uses, and qemu-img commits the disk's copy into the
// base's, named as raw and never by the disk's header, inside the unit
// flattenSandbox describes. The raw copy must come back as the file made
// here, at the base's size. Where the unit cannot run the call fails with
// ErrNoSandbox, and every failure leaves nothing at dst.
func (s *Store) FlattenCheckoutDisk(ctx context.Context, path, base, dst string) (digest string, size int64, err error) {
	fail := func(err error) (string, int64, error) {
		return "", 0, fmt.Errorf("vmimage: flatten %s: %w", path, err)
	}
	if path, err = filepath.Abs(path); err != nil {
		return fail(err)
	}
	if _, err = os.Lstat(dst); err == nil {
		return fail(fmt.Errorf("%s exists", dst))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail(err)
	}
	backing, err := checkoutBacking(path, base)
	if err != nil {
		return fail(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fail(err)
	}
	if !info.Mode().IsRegular() {
		return fail(errors.New("the disk is not a regular file"))
	}
	need, err := copyNeed(path, backing)
	if err != nil {
		return fail(err)
	}
	release, err := s.ledger.Book(disk.Save, need, "a flattened checkout disk")
	if err != nil {
		return fail(err)
	}
	defer release()
	work, err := os.MkdirTemp(s.tmpDir(), "flatten-")
	if err != nil {
		return fail(err)
	}
	defer func() { _ = os.RemoveAll(work) }()
	// A unit property splits its paths at spaces and colons.
	if strings.ContainsAny(work, " \t\n:\"'\\") {
		return fail(fmt.Errorf("%s cannot be named to a systemd unit", work))
	}
	raw, top := filepath.Join(work, "disk.raw"), filepath.Join(work, "top.qcow2")
	for _, c := range [][2]string{{backing, raw}, {path, top}} {
		if err = copyDisk(ctx, c[0], c[1]); err != nil {
			return fail(err)
		}
		// The unit's user owns nothing; the store's directory, which only
		// the server enters, keeps every other user from the copies.
		if err = os.Chmod(c[1], 0o666); err != nil {
			return fail(err)
		}
	}
	// Keep the inode allocated until the identity check, even if unlinked.
	pinned, err := os.Open(raw)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = pinned.Close() }()
	made, err := pinned.Stat()
	if err != nil {
		return fail(err)
	}
	qemu, err := exec.LookPath("qemu-img")
	if err != nil {
		return fail(err)
	}
	if err = runConfined(ctx, "cloudfield-"+filepath.Base(work)+".service", flattenSandbox(raw, top), qemu, "commit", "-q", "-d", "--image-opts",
		"driver=qcow2,file.driver=file,file.filename=/top.qcow2,backing.driver=raw,backing.file.driver=file,backing.file.filename=/disk.raw"); err != nil {
		return fail(err)
	}
	after, err := os.Lstat(raw)
	if err != nil {
		return fail(err)
	}
	if !after.Mode().IsRegular() || !os.SameFile(made, after) || after.Size() != made.Size() {
		return fail(errors.New("the unit did not leave the raw image it was given, at its size"))
	}
	if err = os.Chmod(raw, 0o600); err != nil {
		return fail(err)
	}
	if digest, err = fileDigest(ctx, raw); err != nil {
		return fail(err)
	}
	if err = os.Rename(raw, dst); err != nil {
		return fail(err)
	}
	return digest, after.Size(), nil
}

func checkBlocks(ctx context.Context, path string, want artifact.Digest) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	got, err := artifact.FileBlocks(ctx, f)
	if err == nil && got != want {
		err = errors.New("the image is not of the blocks it was sent with")
	}
	return err
}

// RestoreCheckoutDisk makes a qcow2 checkout disk at path, which must not
// exist, over a copy of the raw image raw, whose SHA-256 must be digest in
// lower-case hex, or whose blocks must be what artifact.BlocksName names, and returns the ID of that base for the caller to
// record. The copy, the bytes the disk will read, is what is hashed; it
// stays beside path as path.parked-<digest>.base, read-only, the only base
// link there. A refused image leaves nothing at or beside path, and raw is
// only read.
func (s *Store) RestoreCheckoutDisk(ctx context.Context, raw, digest, path string) (base string, err error) {
	fail := func(err error) (string, error) {
		return "", fmt.Errorf("vmimage: restore %s: %w", path, err)
	}
	if path, err = filepath.Abs(path); err != nil {
		return fail(err)
	}
	blocks, inBlocks := artifact.ParseBlocksName(digest)
	if sum, hexErr := hex.DecodeString(digest); !inBlocks && (hexErr != nil || len(sum) != sha256.Size) {
		return fail(fmt.Errorf("%q is not a SHA-256", digest))
	}
	if _, err = os.Lstat(path); err == nil {
		return fail(errors.New("a disk is there already"))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail(err)
	}
	info, err := os.Lstat(raw)
	if err != nil {
		return fail(err)
	}
	if !info.Mode().IsRegular() {
		return fail(fmt.Errorf("%s is not a regular file", raw))
	}
	release, err := s.ledger.Book(disk.Growth, uint64(info.Sys().(*syscall.Stat_t).Blocks)*512, "a restored checkout disk")
	if err != nil {
		return fail(err)
	}
	defer release()
	base = parkedPrefix + digest
	pin := RootPin(path, base)
	copied, overlay := pin+".tmp", path+".tmp"
	undo := func(err error) (string, error) {
		return fail(errors.Join(err, removeIfExists(copied), removeIfExists(overlay), removeIfExists(pin)))
	}
	if err = removeIfExists(copied); err != nil {
		return fail(err)
	}
	if err = copyDisk(ctx, raw, copied); err != nil {
		return undo(err)
	}
	if inBlocks {
		err = checkBlocks(ctx, copied, blocks)
	} else if got, sumErr := fileDigest(ctx, copied); sumErr != nil {
		err = sumErr
	} else if got != digest {
		err = fmt.Errorf("the image's SHA-256 is %s, not %s", got, digest)
	}
	if err != nil {
		return undo(err)
	}
	if err = os.Chmod(copied, 0o444); err != nil {
		return undo(err)
	}
	if err = os.Rename(copied, pin); err != nil {
		return undo(err)
	}
	if err = removeIfExists(overlay); err != nil {
		return undo(err)
	}
	if err = newOverlay(ctx, pin, overlay); err != nil {
		return undo(err)
	}
	if err = os.Rename(overlay, path); err != nil {
		return undo(err)
	}
	if err = prunePins(path, pin); err != nil {
		return fail(err)
	}
	return base, nil
}
