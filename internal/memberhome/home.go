package memberhome

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/hostproc"
	profilesvc "github.com/cloudfield-ai/cloudfield/internal/profile"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// HomeEntry is one immediate child of a directory in a member's home. Kind is
// "dir", "file" or "link".
type HomeEntry struct {
	Name   string
	Kind   string
	Size   int64
	Locked bool
}

// HomeError is a refusal whose Reason names only home-relative paths, so it
// can be returned to the member. Err is the ErrConfig* kind it stands for.
type HomeError struct {
	Err    error
	Reason string
}

func (e *HomeError) Error() string { return e.Reason }
func (e *HomeError) Unwrap() error { return e.Err }

func refuse(kind error, format string, args ...any) error {
	return &HomeError{Err: kind, Reason: fmt.Sprintf(format, args...)}
}

func refuseLocked(rel, verb string) error {
	return refuse(ErrConfigDenied, "%s is a credential file; %s it in the Environment terminal", rel, verb)
}

func refusePath(raw string) error {
	return refuse(ErrConfigDenied, "%q is not a path inside the home", raw)
}

// ShippedDenyNames are every shipped harness's credential basenames.
var ShippedDenyNames = sync.OnceValue(func() []string {
	var names []string
	for _, p := range harness.Profiles() {
		names = append(names, p.DenyNames...)
	}
	return names
})

// homeCredentialPaths are the credential files known by where they are, not
// by name. A trailing slash covers everything below except *.pub.
var homeCredentialPaths = []string{githubCredentialPath, ".git-credentials", ".netrc", ".ssh/"}

// homeLocked reports whether rel is a credential file: listed, never read.
func homeLocked(rel string) bool {
	for _, p := range homeCredentialPaths {
		if rel == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(rel, p) && !strings.HasSuffix(rel, ".pub")) {
			return true
		}
	}
	return profilesvc.DeniedBasename(rel, ShippedDenyNames())
}

// pinnedLoginPaths are the home paths a session mounts a login over: a
// shared or added login (the scheduler's loginMounts and addedLoginMounts)
// or the home's own login pinned in place (pinnedLogins). Replacing or
// removing one on the server, outside every session's mount namespace,
// detaches the mounts over it, and a session then runs on whatever the home
// holds there.
var pinnedLoginPaths = sync.OnceValue(func() []string {
	paths := []string{AnthropicProfileDir}
	for _, p := range harness.Profiles() {
		logins, _ := p.LoginPaths()
		paths = append(paths, logins...)
		paths = append(paths, p.PinnedLogins...)
		if ac := p.AccountConfig; ac != nil {
			paths = append(paths, path.Join(ac.Dir, path.Base(ac.File)), ac.Legacy)
		}
	}
	return paths
})

func (m *Manager) homePinned(rel string) bool {
	return slices.Contains(pinnedLoginPaths(), rel) || slices.Contains(m.definedLogins, rel)
}

// terminalPinnedAgents maps the logins the scheduler's pinnedLogins mounts
// over themselves in the Environment terminal, where deleting or renaming one
// fails with EBUSY, to their agent.
var terminalPinnedAgents = sync.OnceValue(func() map[string]string {
	agents := map[string]string{}
	for _, p := range harness.Profiles() {
		for _, rel := range p.PinnedLogins {
			agents[rel] = p.Name
		}
		if ac := p.AccountConfig; ac != nil {
			agents[path.Join(ac.Dir, path.Base(ac.File))] = p.Name
			agents[ac.Legacy] = p.Name
		}
	}
	return agents
})

// terminalPinnedAgentUnder names the agent of a terminal-pinned login inside
// the directory rel, or "".
func terminalPinnedAgentUnder(rel string) string {
	for p, agent := range terminalPinnedAgents() {
		if strings.HasPrefix(p, rel+"/") {
			return agent
		}
	}
	return ""
}

// refusePinned sends the member to the terminal only once no session uses
// the login: a shell without that mount detaches it the same way.
func refusePinned(rel, verb string) error {
	var agent string
	if verb != "edit" && verb != "replace" {
		agent = terminalPinnedAgents()[rel]
	}
	return refuse(ErrConfigDenied, "%s is a login that sessions use; %s", rel, pinnedNextStep(verb, agent))
}

// pinnedNextStep names the terminal for a login it can delete or rename
// (agent empty). Otherwise only Claude Code's login command, claude auth
// login, is known to sign in again over an existing login; gemini's starts
// its chat, which offers a sign-in only without one, so its refusal names no
// step.
func pinnedNextStep(verb, agent string) string {
	switch agent {
	case "claude":
		return fmt.Sprintf("Files cannot %s it, as that would move a running session onto another login. To change that login, run cloudfield agent login claude", verb)
	case "":
	default:
		return fmt.Sprintf("Files cannot %s it, as that would move a running session onto another login", verb)
	}
	return fmt.Sprintf("Files cannot %[1]s it, as that would move a running session onto another login. Stop the sessions that use it, then %[1]s it in the Environment terminal", verb)
}

// homeHoldsCredentials reports whether renaming the directory rel would move
// a homeCredentialPaths entry to a path where it is no longer locked.
func homeHoldsCredentials(rel string) bool {
	for _, p := range homeCredentialPaths {
		if strings.HasPrefix(p, rel+"/") {
			return true
		}
	}
	return false
}

// homeHoldsPinned reports whether the directory rel holds a login path
// sessions mount, which renaming or removing it would take along.
func (m *Manager) homeHoldsPinned(rel string) bool {
	under := func(p string) bool { return strings.HasPrefix(p, rel+"/") }
	return slices.ContainsFunc(pinnedLoginPaths(), under) || slices.ContainsFunc(m.definedLogins, under)
}

// inHome runs op on one path of the member's home under that member's home
// lock. A failure that is only an ErrConfig* kind becomes a refusal naming
// the path.
func (m *Manager) inHome(member domain.MemberID, raw string, allowRoot bool, op func(home *os.Root, rel string) error) error {
	return m.inOpenedHome(member, raw, allowRoot, m.openHome, op)
}

func (m *Manager) inOpenedHome(member domain.MemberID, raw string, allowRoot bool, open func(domain.MemberID) (*os.Root, error), op func(home *os.Root, rel string) error) error {
	rel, err := relPath(raw, allowRoot)
	if err != nil {
		return refusePath(raw)
	}
	home, err := open(member)
	if err != nil {
		return err
	}
	defer func() { _ = home.Close() }()
	defer m.lock(string(member))()
	return homeRefusal(rel, op(home, rel))
}

func homeRefusal(rel string, err error) error {
	var refusal *HomeError
	switch {
	case err == nil, errors.As(err, &refusal):
		return err
	case errors.Is(err, ErrConfigConflict):
		return refuse(ErrConfigConflict, "%s changed on the server; reload it and try again", rel)
	case errors.Is(err, ErrConfigNotFound), errors.Is(err, fs.ErrNotExist):
		return refuse(ErrConfigNotFound, "%s was not found", rel)
	case errors.Is(err, ErrConfigTooLarge):
		return refuse(ErrConfigTooLarge, "%s is over the 64 MiB limit", rel)
	case errors.Is(err, ErrConfigBinary):
		return refuse(ErrConfigBinary, "%s is binary or not valid UTF-8, so it cannot be saved as text", rel)
	case errors.Is(err, ErrConfigDenied):
		return refuse(ErrConfigDenied, "%s is refused: only regular files and folders are served, and symlinks or hard links are never followed", rel)
	}
	return err
}

func openHomeParent(home *os.Root, rel string) (*os.Root, error) {
	parent, err := rootfs.OpenRoot(home, path.Dir(rel))
	if err != nil {
		return nil, homeRefusal(path.Dir(rel), configPathError(err))
	}
	return parent, nil
}

// HomeTree lists every immediate child of a home directory, credential files
// and symlinks included. Sockets, FIFOs and devices are omitted.
func (m *Manager) HomeTree(ctx context.Context, member domain.MemberID, raw string) ([]HomeEntry, error) {
	return m.homeTree(ctx, member, raw, m.openHome)
}

// HomeTreeExisting lists a directory without creating a missing home.
func (m *Manager) HomeTreeExisting(ctx context.Context, member domain.MemberID, raw string) ([]HomeEntry, error) {
	return m.homeTree(ctx, member, raw, m.existingHomeForRead(raw))
}

func (m *Manager) homeTree(ctx context.Context, member domain.MemberID, raw string, open func(domain.MemberID) (*os.Root, error)) ([]HomeEntry, error) {
	var out []HomeEntry
	err := m.inOpenedHome(member, raw, true, open, func(home *os.Root, rel string) error {
		dir, err := rootfs.OpenRoot(home, rel)
		if err != nil {
			return configPathError(err)
		}
		defer func() { _ = dir.Close() }()
		entries, err := fs.ReadDir(dir.FS(), ".")
		if err != nil {
			return err
		}
		out = make([]HomeEntry, 0, len(entries))
		for _, entry := range entries {
			if err = ctx.Err(); err != nil {
				return err
			}
			info, err := entry.Info()
			// Agents write the home while it is listed.
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			var kind string
			switch {
			case info.IsDir():
				kind = "dir"
			case info.Mode().IsRegular():
				kind = "file"
			case info.Mode()&os.ModeSymlink != 0:
				kind = "link"
			default:
				continue
			}
			out = append(out, HomeEntry{
				Name: entry.Name(), Kind: kind, Size: info.Size(),
				Locked: kind == "file" && homeLocked(path.Join(rel, entry.Name())),
			})
		}
		return nil
	})
	return out, err
}

// HomeRead reads one editor file like ConfigRead, from anywhere in the home.
func (m *Manager) HomeRead(ctx context.Context, member domain.MemberID, raw string) (ConfigRead, error) {
	var out ConfigRead
	err := m.inHome(member, raw, false, func(home *os.Root, rel string) (err error) {
		if homeLocked(rel) {
			return refuseLocked(rel, "read")
		}
		out, err = readConfigFile(ctx, home, rel)
		out.Writable = out.Writable && !m.homePinned(rel)
		return err
	})
	return out, err
}

// HomeWrite saves one editor file like ConfigWrite, anywhere in the home.
func (m *Manager) HomeWrite(member domain.MemberID, raw string, content []byte, expected string) (ConfigRead, error) {
	var out ConfigRead
	err := m.inHome(member, raw, false, func(home *os.Root, rel string) (err error) {
		switch {
		case len(content) > ConfigMaxFileBytes:
			return ErrConfigTooLarge
		case isConfigBinary(content):
			return ErrConfigBinary
		case homeLocked(rel):
			return refuseLocked(rel, "edit")
		case m.homePinned(rel):
			return refusePinned(rel, "edit")
		}
		out, err = writeConfigFile(home, home, rel, content, expected)
		if expected == "" && errors.Is(err, ErrConfigConflict) {
			return refuse(ErrConfigConflict, "%s already exists", rel)
		}
		return err
	})
	return out, err
}

// HomeMkdir creates one directory whose parent exists.
func (m *Manager) HomeMkdir(member domain.MemberID, raw string) error {
	return m.inHome(member, raw, false, func(home *os.Root, rel string) error {
		parent, err := openHomeParent(home, rel)
		if err != nil {
			return err
		}
		defer func() { _ = parent.Close() }()
		name := path.Base(rel)
		if err = parent.Mkdir(name, 0o700); errors.Is(err, fs.ErrExist) {
			return refuse(ErrConfigConflict, "%s already exists", rel)
		} else if err != nil {
			return err
		}
		return chownLikeHomeAt(home, parent, name)
	})
}

// HomeRename renames or moves a file, directory or symlink without replacing
// anything at the destination. A credential file stays where it is locked.
func (m *Manager) HomeRename(member domain.MemberID, rawFrom, rawTo string) error {
	return m.inHome(member, rawFrom, false, func(home *os.Root, from string) error {
		to, err := relPath(rawTo, false)
		if err != nil {
			return refusePath(rawTo)
		}
		if m.homePinned(from) {
			return refusePinned(from, "rename or move")
		}
		if homeLocked(from) {
			return refuseLocked(from, "rename or move")
		}
		if m.homeHoldsPinned(from) {
			return refuse(ErrConfigDenied, "%s holds a login that sessions use; %s", from, pinnedNextStep("rename or move", ""))
		}
		if homeHoldsCredentials(from) {
			return refuse(ErrConfigDenied, "%s holds credential files; rename or move it in the Environment terminal", from)
		}
		if strings.HasPrefix(to, from+"/") {
			return refuse(ErrConfigDenied, "%s cannot be moved into itself", from)
		}
		source, err := openHomeParent(home, from)
		if err != nil {
			return err
		}
		defer func() { _ = source.Close() }()
		target, err := openHomeParent(home, to)
		if err != nil {
			return err
		}
		defer func() { _ = target.Close() }()
		err = rootfs.RenameNoReplace(source, path.Base(from), target, path.Base(to))
		if errors.Is(err, fs.ErrExist) {
			return refuse(ErrConfigConflict, "%s already exists", to)
		}
		return err
	})
}

// HomeRemove deletes a file or symlink, or a directory with everything in it.
func (m *Manager) HomeRemove(member domain.MemberID, raw string) error {
	return m.inHome(member, raw, true, func(home *os.Root, rel string) error {
		switch {
		case rel == ".":
			return refuse(ErrConfigDenied, "the home itself cannot be deleted")
		case m.homePinned(rel):
			return refusePinned(rel, "delete")
		case m.homeHoldsPinned(rel):
			return refuse(ErrConfigDenied, "%s holds a login that sessions use; %s", rel, pinnedNextStep("delete", terminalPinnedAgentUnder(rel)))
		}
		parent, err := openHomeParent(home, rel)
		if err != nil {
			return err
		}
		defer func() { _ = parent.Close() }()
		name := path.Base(rel)
		if _, err = parent.Lstat(name); err != nil {
			return err
		}
		return parent.RemoveAll(name)
	})
}

// HomeUpload writes one file of arbitrary bytes, creating missing parent
// directories. An existing file is replaced only with overwrite and keeps its
// mode; a new one gets mode.
func (m *Manager) HomeUpload(member domain.MemberID, raw string, content []byte, overwrite bool, mode os.FileMode) error {
	return m.inHome(member, raw, false, func(home *os.Root, rel string) error {
		if len(content) > ConfigMaxFileBytes {
			return ErrConfigTooLarge
		}
		info, err := configTargetInfo(home, rel)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		case info.IsDir():
			return refuse(ErrConfigDenied, "%s is a folder", rel)
		case !info.Mode().IsRegular():
			return ErrConfigDenied
		case !overwrite:
			return refuse(ErrConfigConflict, "%s already exists", rel)
		case m.homePinned(rel):
			return refusePinned(rel, "replace")
		default:
			mode = info.Mode().Perm()
		}
		if err := ensureDirPathOwned(home, home, path.Dir(rel), true); err != nil {
			return err
		}
		return atomicConfigWrite(home, home, rel, content, mode, "", info)
	})
}

// HomeLockTarget opens the regular file at raw for a lookup of the locks on
// it; the caller closes it. A credential file is opened too: the lookup
// never reads it. A file on another mount than the home's, such as one an
// operator bound under it, is refused: its locks are not the home's. So is
// a file on Btrfs or overlayfs, where its device and inode number can name
// another member's file too.
func (m *Manager) HomeLockTarget(member domain.MemberID, raw string) (*os.File, error) {
	var out *os.File
	err := m.inHome(member, raw, false, func(home *os.Root, rel string) error {
		root, err := home.Open(".")
		if err != nil {
			return err
		}
		defer func() { _ = root.Close() }()
		f, _, err := openConfigFile(home, rel)
		if err != nil {
			return err
		}
		rootMount, rootErr := hostproc.MountID("/proc", root)
		fileMount, fileErr := hostproc.MountID("/proc", f)
		if err = errors.Join(rootErr, fileErr); err != nil || rootMount != fileMount {
			_ = f.Close()
			if err != nil {
				// %v: a missing fdinfo of this process is no missing file.
				return fmt.Errorf("read the mount of %s: %v", rel, err)
			}
			return refuse(ErrConfigDenied, "%s is on another mount than the home", rel)
		}
		kind, err := repeatsInodes(f)
		if err != nil || kind != "" {
			_ = f.Close()
			if err != nil {
				return fmt.Errorf("read the file system of %s: %v", rel, err)
			}
			return refuse(ErrConfigDenied, "%s is on %s: locks cannot be told apart on this file system", rel, kind)
		}
		out = f
		return nil
	})
	return out, err
}

// HomeDownload returns the bytes of one regular file up to ConfigMaxFileBytes.
func (m *Manager) HomeDownload(member domain.MemberID, raw string) ([]byte, error) {
	return m.HomeDownloadAtMost(member, raw, ConfigMaxFileBytes)
}

// HomeDownloadAtMost is HomeDownload refusing, with ErrConfigTooLarge, a
// file over limit bytes before reading more than limit+1 of them.
func (m *Manager) HomeDownloadAtMost(member domain.MemberID, raw string, limit int64) ([]byte, error) {
	return m.homeDownloadAtMost(member, raw, limit, m.openHome)
}

// HomeReadExisting is HomeDownloadAtMost that never creates the home: a
// member who has none has no file, ErrConfigNotFound.
func (m *Manager) HomeReadExisting(member domain.MemberID, raw string, limit int64) ([]byte, error) {
	return m.homeDownloadAtMost(member, raw, limit, m.existingHomeForRead(raw))
}

func (m *Manager) existingHomeForRead(raw string) func(domain.MemberID) (*os.Root, error) {
	return func(member domain.MemberID) (*os.Root, error) {
		home, err := m.openExistingHome(member)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, refuse(ErrConfigNotFound, "%s was not found", raw)
		}
		return home, err
	}
}

func (m *Manager) homeDownloadAtMost(member domain.MemberID, raw string, limit int64, open func(domain.MemberID) (*os.Root, error)) ([]byte, error) {
	var out []byte
	err := m.inOpenedHome(member, raw, false, open, func(home *os.Root, rel string) (err error) {
		if homeLocked(rel) {
			return refuseLocked(rel, "read")
		}
		out, err = readBytesAtMost(home, rel, limit)
		if err == nil && int64(len(out)) > limit {
			err = ErrConfigTooLarge
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
