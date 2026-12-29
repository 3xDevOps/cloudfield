package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/macinstall"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

// adminInstaller installs one staged file through the platform's
// administrator dialog. It is the one step that runs with privileges, and
// it runs outside this process.
type adminInstaller func(ctx context.Context, req macinstall.Request, prompt string) error

// adminInstall is the installer behind UpdateWithAuthorization, a variable
// so tests can stand in for the dialog.
var adminInstall adminInstaller = macinstall.Install

// adminPlatform reports whether this OS has the administrator dialog the
// authorized path relies on. Only macOS does: Linux desktops have polkit,
// but Cloudfield's Linux installs are servers and terminals, where sudo is
// the right tool. A variable so the path is testable off a Mac.
var adminPlatform = runtime.GOOS == "darwin"

// checkRootOwner reports whether an authorized install must leave a
// root-owned file, which it does wherever root made the copy. A variable
// so a test can take the authorized path as an ordinary user.
var checkRootOwner = runtime.GOOS == "darwin"

// hasGUISession reports whether the dialog has a screen to appear on. A
// variable so tests off a Mac can say yes.
var hasGUISession = macinstall.HasGUISession

// canAuthorize reports whether an unwritable dir is one the administrator
// dialog may install into: this is the platform with the dialog, there
// is a GUI session for it, and only root can write the directory or any
// directory above it. That last condition is what the privileged command
// relies on. It stages a temp file in that directory by name and renames
// it over the binary by path, and a directory some other account can
// write - or an ancestor it could swap for a symlink - would let that
// account redirect root's copy, chmod and rename between its steps. Such
// a directory, one user's Homebrew prefix used by another account or a
// root-owned bin directory under a user's home, gets the sudo command
// instead: sudo stages with O_EXCL and renames its own inode, which the
// fixed shell command cannot.
func canAuthorize(dir string) bool {
	return adminPlatform && hasGUISession() && pathIsRootOnly(dir)
}

// pathIsRootOnly reports whether dir and every directory above it are
// root's alone. A variable so tests, which cannot create a root-owned
// directory, can check the same rule against directories of their own.
var pathIsRootOnly = func(dir string) bool { return ownedOnlyBy(dir, 0, "/") }

// ownedOnlyBy walks from dir up to top, inclusive, and reports whether
// every directory on the way is owned by uid, is not a symlink, has no
// group or other write bit, and carries no access control list.
func ownedOnlyBy(dir string, uid uint32, top string) bool {
	return firstShared(dir, top, hasACL, uid) == ""
}

// firstShared is sharedReason of the first directory from dir up to top,
// inclusive, that has one.
func firstShared(dir, top string, acl func(string) string, uids ...uint32) string {
	for p := dir; ; p = filepath.Dir(p) {
		if why := sharedReason(p, acl, uids...); why != "" {
			return why
		}
		if p == top || p == filepath.Dir(p) {
			return ""
		}
	}
}

// sharedReason says why p does not count as a directory that only uids can
// write, empty when it does. acl reads p's access control list in the same
// way. It runs before the mode test because the mode's group bits show a
// Linux list's mask, and after the owner test because it takes the owner for
// one of uids.
func sharedReason(p string, acl func(string) string, uids ...uint32) string {
	info, err := os.Lstat(p)
	if err != nil {
		return fmt.Sprintf("%s cannot be examined: %v", p, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return p + " is a link"
	}
	if !info.IsDir() {
		return p + " is not a folder"
	}
	owner, ok := fileOwner(info)
	if !ok {
		return "the owner of " + p + " cannot be read"
	}
	if !slices.Contains(uids, owner) {
		if len(uids) > 1 {
			return fmt.Sprintf("%s belongs to user %d, not to you or root", p, owner)
		}
		return fmt.Sprintf("%s belongs to user %d, not to you", p, owner)
	}
	if why := acl(p); why != "" {
		return why
	}
	switch perm := info.Mode().Perm(); {
	case perm&0o022 == 0o022:
		return fmt.Sprintf("the mode of %s lets its group and others write; %s", p, writeRemedy(p, "go-w"))
	case perm&0o020 != 0:
		return fmt.Sprintf("the mode of %s lets its group write; %s", p, writeRemedy(p, "g-w"))
	case perm&0o002 != 0:
		return fmt.Sprintf("the mode of %s lets others write; %s", p, writeRemedy(p, "o-w"))
	}
	return ""
}

// writeRemedy is what to do about p, a folder whose mode change would close.
// A folder with the sticky bit, such as /tmp, is shared on purpose and must
// stay writable.
func writeRemedy(p, change string) string {
	if info, err := os.Lstat(p); err == nil && info.Mode()&os.ModeSticky != 0 {
		return "its sticky bit does not change that, so keep the client in a folder of your own, such as ~/.local/bin"
	}
	return fmt.Sprintf("its owner can clear that with `chmod %s %s`", change, shellquote.Quote(p))
}

// hasACL says that p carries an access control list, which can grant another
// account write access that the mode bits do not show, and is empty when it
// does not. Go has no ACL API; `ls -ld` marks such an entry with a trailing
// "+" in the mode column on macOS and on Linux alike. An ls that fails counts
// as an ACL: the answer decides whether root may write here, and a guess in
// the permissive direction is the wrong guess.
func hasACL(p string) string {
	out, err := exec.Command("/bin/ls", "-ld", p).Output()
	if err != nil {
		return fmt.Sprintf("`ls -ld %s` failed: %v", shellquote.Quote(p), err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return fmt.Sprintf("`ls -ld %s` printed nothing", shellquote.Quote(p))
	}
	if strings.HasSuffix(fields[0], "+") {
		return p + " has an access list"
	}
	return ""
}

// Update replaces the running binary - and cloudfield-server beside it on a
// Linux server host - with tag's release assets from baseURL, returning
// the paths it replaced in order. It prints nothing: callers report. It
// never asks for privileges: a binary this user cannot write is refused
// with the sudo command to run. It creates no second names: the caller
// runs Link, whose failure must never fail the update.
func Update(ctx context.Context, baseURL, tag string) ([]string, error) {
	replaced, err := update(ctx, baseURL, tag, nil)
	return paths(replaced), err
}

// UpdateStarted is Update of the binary at self, the path the caller
// checked, for an update nobody asked for: the release must
// pass CheckAutomatic, and every downloaded binary is started first and
// must report tag as its version. It keeps the previous build: restore puts
// it back when the new one cannot take over, and RemoveKept deletes it. The
// caller holds Lock until then.
func UpdateStarted(ctx context.Context, baseURL, self, tag string) (restore func() error, err error) {
	replaced, err := updateAt(ctx, baseURL, tag, self, nil, true)
	if err != nil {
		return nil, err
	}
	return func() error {
		var errs []error
		for _, s := range replaced {
			errs = append(errs, s.restore())
		}
		return errors.Join(errs...)
	}, nil
}

func paths(replaced []*Staged) []string {
	var out []string
	for _, s := range replaced {
		out = append(out, s.Path())
	}
	return out
}

// UpdateWithAuthorization is Update for a caller with a GUI session: on
// macOS, a binary this user cannot write is installed through the
// system's administrator dialog instead of being refused. Everywhere
// else it behaves exactly like Update.
func UpdateWithAuthorization(ctx context.Context, baseURL, tag string) ([]string, error) {
	replaced, err := update(ctx, baseURL, tag, adminInstall)
	return paths(replaced), err
}

func update(ctx context.Context, baseURL, tag string, admin adminInstaller) ([]*Staged, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate this binary: %w", err)
	}
	return updateAt(ctx, baseURL, tag, self, admin, false)
}

func updateAt(ctx context.Context, baseURL, tag, self string, admin adminInstaller, start bool) ([]*Staged, error) {
	// A Linux box with cloudfield-server next to the CLI is a server host;
	// update both so the pair never skews. Elsewhere the server asset does
	// not exist and there is nothing to update.
	var companions []string
	if runtime.GOOS == "linux" {
		companions = append(companions, "cloudfield-server")
	}
	return replaceBinaries(ctx, baseURL, tag, self, "cloudfield", companions, admin, start)
}

// UpdateBinaries replaces the binary at self with tag's release asset
// named primary, along with each companion asset that already sits beside
// it, and returns the paths it replaced in order. Symlinks are resolved so
// the real file is swapped rather than the link. It never asks for
// privileges.
//
// Every asset is downloaded and verified against tag's signed manifest
// before any of them is replaced, so a bad tag, an unsigned release, a
// network error, or a checksum mismatch leaves
// every binary exactly as it was - a half-updated pair is worse than no
// update, because the CLI and the server would disagree about the
// protocol. Only the renames at the end can leave a partial swap, and a
// rename within one directory fails only when the filesystem does; the
// error then names which binaries were already replaced.
func UpdateBinaries(ctx context.Context, baseURL, tag, self, primary string, companions ...string) ([]string, error) {
	return updateBinaries(ctx, baseURL, tag, self, primary, companions, nil)
}

func updateBinaries(ctx context.Context, baseURL, tag, self, primary string, companions []string, admin adminInstaller) ([]string, error) {
	replaced, err := replaceBinaries(ctx, baseURL, tag, self, primary, companions, admin, false)
	return paths(replaced), err
}

func replaceBinaries(ctx context.Context, baseURL, tag, self, primary string, companions []string, admin adminInstaller, start bool) ([]*Staged, error) {
	self, err := filepath.EvalSymlinks(self)
	if err != nil {
		return nil, fmt.Errorf("resolve this binary: %w", err)
	}
	dir := filepath.Dir(self)
	stageDir := dir
	authorize := false
	if err := CheckWritable(dir); err != nil {
		// Anything but a permission error - a read-only filesystem, a
		// directory that is gone - is not something a password fixes.
		if admin == nil || !errors.Is(err, os.ErrPermission) || !canAuthorize(dir) {
			return nil, err
		}
		// The tag reaches the dialog's text, so it is checked here even
		// though it came from the release redirect that Check resolved.
		if !ValidTag(tag) {
			return nil, fmt.Errorf("%q is not a release tag", tag)
		}
		if stageDir, err = privateStageDir(); err != nil {
			return nil, err
		}
		authorize = true
	}

	suffix := "-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		suffix += ".exe"
	}
	targets := []struct{ asset, dst string }{{primary + suffix, self}}
	for _, name := range companions {
		path, ok := Beside(self, name)
		if !ok {
			continue
		}
		// A companion that is a link may resolve outside dir, which the
		// check above did not cover.
		if d := filepath.Dir(path); !authorize && d != dir {
			if err := CheckWritable(d); err != nil {
				return nil, err
			}
		}
		targets = append(targets, struct{ asset, dst string }{name + suffix, path})
	}

	m, merr := fetchManifest(ctx, baseURL, tag)
	if merr != nil {
		return nil, merr
	}
	if start {
		if err := CheckAutomatic(m); err != nil {
			return nil, err
		}
	}
	staged := make([]*Staged, 0, len(targets))
	defer func() {
		for _, s := range staged {
			s.Discard()
		}
	}()
	for _, t := range targets {
		in := stageDir
		if !authorize {
			in = filepath.Dir(t.dst)
		}
		if start {
			RemoveStaleStaged(t.dst)
		}
		s, serr := stageIn(ctx, m, t.asset, t.dst, in)
		if serr != nil {
			return nil, serr
		}
		staged = append(staged, s)
		if !start {
			continue
		}
		got, verr := ReportedVersion(s.tmp)
		if verr != nil {
			return nil, fmt.Errorf("the downloaded %s does not start: %w", t.asset, verr)
		}
		if got != tag {
			return nil, fmt.Errorf("the downloaded %s reports version %s, not %s", t.asset, got, tag)
		}
	}

	replaced := make([]*Staged, 0, len(staged))
	for _, s := range staged {
		var cerr error
		if authorize {
			cerr = s.installWithAuthorization(ctx, admin, tag)
		} else {
			if start {
				cerr = s.keep()
			}
			if cerr == nil {
				cerr = s.commitChecked()
			}
			if cerr != nil && start && s.committed {
				cerr = errors.Join(cerr, s.restore())
			} else if cerr != nil && start {
				RemoveKept(s.dst)
			}
		}
		if cerr != nil {
			if len(replaced) == 0 {
				return nil, cerr
			}
			return replaced, fmt.Errorf("replaced %s but %w", strings.Join(paths(replaced), ", "), cerr)
		}
		replaced = append(replaced, s)
	}
	return replaced, nil
}

// installWithAuthorization has root copy the staged file over its
// destination through the administrator dialog, then checks the result
// as this user: root wrote what it was asked to and nothing else. Each
// staged file is one dialog; on macOS there is exactly one, the CLI, so
// the user is asked once. The staged file stays for Discard: root copied
// it rather than renaming it, so committed is never set.
func (s *Staged) installWithAuthorization(ctx context.Context, admin adminInstaller, tag string) error {
	prompt := fmt.Sprintf("Cloudfield wants to replace %s with Cloudfield %s. "+
		"macOS shows this request as osascript, the tool Cloudfield asks through. "+
		"Cloudfield never sees your password.", s.dst, tag)
	req := macinstall.Request{Src: s.tmp, Dst: s.dst, SHA256: s.sum}
	for _, n := range shortNames {
		if filepath.Base(s.dst) == n.bin {
			req.Links = append(req.Links, filepath.Join(filepath.Dir(s.dst), n.link))
		}
	}
	err := admin(ctx, req, prompt)
	switch {
	case err == nil:
		return verifyInstalled(s.dst, s.sum)
	case errors.Is(err, macinstall.ErrCanceled), errors.Is(err, macinstall.ErrNoSession):
		// Nothing was attempted on the file; the dialog's own line is the
		// whole story, and the prompt already named the path.
		return err
	}
	return fmt.Errorf("replace %s: %w", s.dst, err)
}

// verifyInstalled checks the binary root left behind: a regular file,
// executable, root-owned on the platform that asked root, and hashing to
// the release digest. Root already compared its copy, so a mismatch here
// means something replaced the file after that, and the caller must not
// run it.
func verifyInstalled(dst, sum string) error {
	info, err := os.Lstat(dst)
	if err != nil {
		return fmt.Errorf("inspect installed %s: %w", dst, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("installed %s is not a regular file; do not run it", dst)
	}
	if info.Mode().Perm() != 0o755 {
		return fmt.Errorf("installed %s has mode %v, want 0755", dst, info.Mode().Perm())
	}
	if uid, ok := fileOwner(info); checkRootOwner && ok && uid != 0 {
		return fmt.Errorf("installed %s is owned by uid %d, not root; do not run it", dst, uid)
	}
	got, err := fileSHA256(dst)
	if err != nil {
		return fmt.Errorf("hash installed %s: %w", dst, err)
	}
	if got != sum {
		return fmt.Errorf("installed %s does not match the release checksum; do not run it", dst)
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// privateStageDir returns a directory of this user's own to stage a
// download in when the binary's directory is root's: <user cache>/cloudfield/
// update, beside the desktop build's directory. It is created 0700 and
// refused when something else is there - a symlink, another user's
// directory - because root will read from it.
func privateStageDir() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find a directory to stage the update in: %w", err)
	}
	dir := filepath.Join(cache, "cloudfield", "update")
	if err = os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", filepath.Dir(dir), err)
	}
	if err = os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory; remove it and retry", dir)
	}
	if uid, ok := fileOwner(info); ok && uid != uint32(os.Getuid()) {
		return "", fmt.Errorf("%s is owned by uid %d, not this user; remove it and retry", dir, uid)
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", fmt.Errorf("make %s private: %w", dir, err)
		}
	}
	return dir, nil
}

// currentUID is this user, a variable so a test can be another one.
var currentUID = func() uint32 { return uint32(os.Geteuid()) }

// CheckAutomatic refuses a release that an update nobody asked for must not
// install: one that does not move the running client forward, or that the
// client's own channel does not take.
func CheckAutomatic(m Manifest) error {
	if err := Downgrade(Running(), m.Release()); err != nil {
		return err
	}
	return m.AcceptedOn(Running().Channel)
}

// InstalledBehind reads the version of the binary at self and reports
// whether tag is ahead of it by the server gate's order, with the builds
// their signed manifests carry. The caller holds Lock, so another process
// that just updated is seen.
func InstalledBehind(ctx context.Context, baseURL, self, tag string) (installed string, behind bool, err error) {
	if installed, err = ReportedVersion(self); err != nil {
		return "", false, fmt.Errorf("read the version of %s: %w", self, err)
	}
	if installed == tag {
		return installed, false, nil
	}
	target, err := fetchManifest(ctx, baseURL, tag)
	if err != nil {
		return "", false, err
	}
	release := Running()
	if installed != release.Version {
		m, merr := fetchManifest(ctx, baseURL, installed)
		if merr != nil {
			return "", false, fmt.Errorf("order the installed %s: %w", installed, merr)
		}
		release = m.Release()
	}
	return installed, Ahead(target.Release(), release), nil
}

// staleStaged is older than any download still under way: an update from
// before Lock stages here without taking it.
const staleStaged = time.Hour

// RemoveStaleStaged removes the files an update left beside dst when it was
// killed. The caller holds Lock.
func RemoveStaleStaged(dst string) {
	dir := filepath.Dir(dst)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		suffix, ok := strings.CutPrefix(e.Name(), "."+filepath.Base(dst)+".update-")
		if !ok || suffix == "" || strings.Trim(suffix, "0123456789") != "" || !e.Type().IsRegular() {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > staleStaged {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// soleOwnerTop is where CheckSoleOwner stops walking up.
var soleOwnerTop = "/"

// SoleOwnerTopForTest makes CheckSoleOwner stop at dir, since a test's own
// directories lie under a shared /tmp. It panics outside a test binary.
func SoleOwnerTopForTest(dir string) {
	if !testing.Testing() {
		panic("selfupdate: SoleOwnerTopForTest called outside a test")
	}
	soleOwnerTop = dir
}

// ServerBeside reports whether cloudfield-server sits beside the binary at
// self, whose update is then the server's.
func ServerBeside(self string) bool {
	_, ok := Beside(self, "cloudfield-server")
	return ok
}

// CheckSoleOwner refuses the binary at self, a path with its symlinks
// resolved, unless it and its directory are this user's and nobody but
// this user and root can write that directory or any above it. An update
// nobody asked for needs both: other accounts may run a shared binary, and
// one that can write a directory on the way could swap a verified download
// before it is renamed. Windows has no mode bits to read,
// so there the binary must be in the user's own local app data.
func CheckSoleOwner(self string) error {
	if runtime.GOOS == "windows" {
		local, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		if rel, rerr := filepath.Rel(local, self); rerr != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("%s is outside %s, so other users may share it", self, local)
		}
		return nil
	}
	info, err := os.Lstat(self)
	if err != nil {
		return err
	}
	if uid, ok := fileOwner(info); !ok || uid != currentUID() {
		return fmt.Errorf("%s belongs to another user", self)
	}
	dir := filepath.Dir(self)
	if why := sharedReason(dir, aclReason, currentUID()); why != "" {
		return errors.New(why)
	}
	if why := firstShared(dir, soleOwnerTop, aclReason, currentUID(), 0); why != "" {
		return fmt.Errorf("%s; that folder holds %s", why, self)
	}
	return nil
}

// executable is os.Executable, behind a variable so a test can stand in
// for the running binary.
var executable = os.Executable

// CheckWritable proves dir accepts a new file before anything is
// downloaded: Apply stages there, and a rename that fails after a
// hundred-megabyte download is a worse way to learn the binary lives in a
// root-owned directory. It is also how the server reports whether it can
// update itself at all. A refusal names the update command by
// CommandName of the running binary.
func CheckWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".cloudfield-update-probe-*")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			name := "cloudfield"
			if self, serr := executable(); serr == nil {
				if self, serr = filepath.EvalSymlinks(self); serr == nil {
					name = CommandName(self)
				}
			}
			// The wrapped error comes first so the command to copy ends
			// the sentence instead of running into a second colon.
			rerun := "re-run as `sudo " + name + " update`"
			if runtime.GOOS == "windows" {
				rerun = "re-run `" + name + " update` from an elevated terminal"
			}
			return fmt.Errorf("%w: %s is not writable by this user; %s", err, dir, rerun)
		}
		return fmt.Errorf("stage an update in %s: %w", dir, err)
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		return fmt.Errorf("close probe file in %s: %w", dir, err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("remove probe file in %s: %w", dir, err)
	}
	return nil
}
