package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/credscan"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// ErrScopedSessions refuses what --scoped-sessions does not offer.
var ErrScopedSessions = errors.New("scoped sessions")

const (
	signInScratchTag = "sign-in-"
	// scopedTerminalNotice tells a member what an open environment terminal
	// lets the machine it runs on reach.
	scopedTerminalNotice = "While this terminal is open, the machine it runs on can read and change your home files. Your agent logins and the credential files Cloudfield knows of are hidden from it. Other secrets in your home are not."
	// scopedEmptiedNote starts the timeline note of a scoped start that
	// set variables empty, which ends with their names.
	scopedEmptiedNote = "This session started without these variables, which could hold a GitHub login a scoped session does not get: "
)

// terminalCredentials are hidden from a scoped environment terminal beside
// the agents' logins and what a carried session's home hides: where the
// container, package, cloud and forge tools named keep a login.
var terminalCredentials = []string{
	".docker/config.json", ".npmrc", ".yarnrc.yml", ".pypirc", ".cargo/credentials.toml", ".cargo/credentials", ".gem/credentials",
	".aws", ".azure", ".config/gcloud", ".kube/config", ".terraform.d/credentials.tfrc.json", ".config/glab-cli", ".config/hub",
}

// homeScope is what a scoped session or sign-in sees of its member's home:
// write are the paths it writes through, read the roots it reads, and
// denied the paths it never sees, whatever lies above them. Every path is
// relative to the home. Nothing outside write and read is exported.
type homeScope struct {
	write, read, denied []string
	// covered are directories a disk of the session's own is mounted
	// over, which shows of the home only what the scope writes there.
	covered []string
}

func under(rel, dir string) bool { return strings.HasPrefix(rel, dir+"/") }

func (h homeScope) special(rel string) bool {
	return slices.ContainsFunc(slices.Concat(h.write, h.denied), func(p string) bool { return under(p, rel) })
}

// scopeFor is the scope of a session on profile, or with signIn the scope
// of a sign-in, which gets the agent's program and nothing else of the
// home. added says the session runs on an added login, mounted from
// outside the home: the home's own login is then no part of it.
func scopeFor(profile harness.Profile, signIn, added bool) (homeScope, error) {
	var scope homeScope
	own, err := profile.LoginPaths()
	if err != nil {
		return scope, fmt.Errorf("scheduler: %w", err)
	}
	for _, other := range harness.Profiles() {
		logins, loginErr := other.LoginPaths()
		if loginErr != nil {
			return scope, fmt.Errorf("scheduler: %w", loginErr)
		}
		scope.denied = append(scope.denied, logins...)
	}
	scope.read = profile.BorrowRoots()
	if signIn {
		return scope, nil
	}
	if !added {
		scope.denied = slices.DeleteFunc(scope.denied, func(p string) bool { return slices.Contains(own, p) })
		scope.write = own
	}
	scope.write = append(slices.Clip(scope.write), profile.Conversations...)
	for _, w := range scope.write {
		if slices.ContainsFunc(scope.denied, func(d string) bool { return d == w || under(d, w) || under(w, d) }) {
			return scope, fmt.Errorf("scheduler: %w: %s keeps ~/%s where another agent keeps a login, so its sessions cannot run with a scoped home", ErrScopedSessions, profile.Name, w)
		}
	}
	if root := profile.LocalRoot; root != "" && !path.IsAbs(root) {
		scope.read = append(scope.read, root)
	}
	scope.read = append(scope.read, ".gitconfig")
	// The session's account file is a copy of its own.
	scope.denied = append(scope.denied, accountFiles(profile)...)
	for _, state := range profile.VMState {
		scope.covered = append(scope.covered, state.Dir)
	}
	return scope, nil
}

// exports lists the mounts of scope from the member home at homePath, each
// a subpath of it and none beneath another: a directory that holds a path
// the scope writes or denies is not exported whole but entry by entry. A
// symlink is never exported. A .gitconfig that holds a credential, or
// that cannot be read for one, is left out.
func (h homeScope) exports(homePath, home string) ([]runtime.Mount, error) {
	root, err := os.OpenRoot(homePath)
	if err != nil {
		return nil, fmt.Errorf("scheduler: open the member home: %w", err)
	}
	defer func() { _ = root.Close() }()
	var mounts []runtime.Mount
	add := func(rel string, readOnly bool) {
		mounts = append(mounts, runtime.Mount{HostPath: homePath, Subpath: rel, ContainerPath: path.Join(home, rel), ReadOnly: readOnly})
	}
	var walk func(rel string) error
	walk = func(rel string) error {
		info, statErr := root.Lstat(rel)
		if errors.Is(statErr, fs.ErrNotExist) {
			return nil
		}
		if statErr != nil {
			return fmt.Errorf("scheduler: read ~/%s for the scoped home: %w", rel, statErr)
		}
		if !info.IsDir() && !info.Mode().IsRegular() || slices.Contains(h.denied, rel) || slices.ContainsFunc(mounts, func(m runtime.Mount) bool { return m.Subpath == rel }) {
			return nil
		}
		if slices.Contains(h.write, rel) {
			add(rel, false)
			return nil
		}
		if slices.Contains(h.covered, rel) {
			for _, w := range h.write {
				if under(w, rel) {
					if walkErr := walk(w); walkErr != nil {
						return walkErr
					}
				}
			}
			return nil
		}
		if !info.IsDir() || !h.special(rel) {
			if rel == ".gitconfig" {
				if held, scanErr := credscan.GitConfigs(root, []string{rel}, true); scanErr != nil || len(held) > 0 {
					return nil
				}
			}
			add(rel, true)
			return nil
		}
		dir, openErr := root.Open(rel)
		if openErr != nil {
			return fmt.Errorf("scheduler: read ~/%s for the scoped home: %w", rel, openErr)
		}
		names, readErr := dir.Readdirnames(-1)
		_ = dir.Close()
		if readErr != nil {
			return fmt.Errorf("scheduler: read ~/%s for the scoped home: %w", rel, readErr)
		}
		slices.Sort(names)
		for _, name := range names {
			if walkErr := walk(path.Join(rel, name)); walkErr != nil {
				return walkErr
			}
		}
		return nil
	}
	for _, rel := range slices.Concat(h.write, h.read) {
		if slices.ContainsFunc(h.write, func(w string) bool { return under(rel, w) }) {
			continue
		}
		if err = walk(rel); err != nil {
			return nil, err
		}
	}
	return mounts, nil
}

// check refuses a mount of a member home that scope does not allow, so a
// mount a later change adds to a plan is not exported by oversight.
func (h homeScope) check(mounts []runtime.Mount, homes, homePath string) error {
	for _, m := range mounts {
		if m.HostPath != homes && !strings.HasPrefix(m.HostPath, homes+string(filepath.Separator)) {
			continue
		}
		rel := m.Subpath
		within := func(p string) bool { return rel == p || under(rel, p) }
		switch {
		case m.HostPath != homePath || rel == "":
		case slices.ContainsFunc(h.denied, func(d string) bool { return within(d) || under(d, rel) }):
		case slices.ContainsFunc(h.write, within):
			continue
		case m.ReadOnly && slices.ContainsFunc(h.read, within):
			continue
		}
		return fmt.Errorf("scheduler: %w: %s at %s is not part of the scoped home", ErrScopedSessions, filepath.Join(m.HostPath, m.Subpath), m.ContainerPath)
	}
	return nil
}

// accountFiles are the member's account file of profile, which may hold an
// API key, and the agent's backups of it, each relative to the home.
func accountFiles(profile harness.Profile) []string {
	ac := profile.AccountConfig
	if ac == nil {
		return nil
	}
	return []string{ac.File, ac.Legacy, path.Join(ac.Dir, path.Base(ac.File)), path.Join(ac.Dir, memberhome.LoginBackups)}
}

// scopedHomeLayer is the home of a scoped session or sign-in: a directory
// of its own among the sandbox's files, in place of the member home, which
// only user reads. It is user's, not root's: the VM runtime forwards the
// sockets of a directory only root writes, and the session writes this one.
// A session's is removed with its sandbox's files, and a sign-in starts on
// nothing an earlier one of its login left.
func (s *Scheduler) scopedHomeLayer(ctx context.Context, run *domain.Run, purpose EnvironmentPurpose, home, user string) (runtime.Mount, error) {
	uid, gid, _ := strings.Cut(user, ":")
	u, uidErr := strconv.Atoi(uid)
	g, gidErr := strconv.Atoi(gid)
	if err := errors.Join(uidErr, gidErr); err != nil {
		return runtime.Mount{}, fmt.Errorf("scheduler: %w: the session user %q is not a uid:gid to give the home to", ErrScopedSessions, user)
	}
	name := filepath.Join(string(run.ID), "home")
	if purpose == EnvironmentPurposeLogin {
		name = signInScratchTag + string(run.AccountLogin)
		if err := s.cfg.RemoveAll(ctx, filepath.Join(s.scratchRoot(), name)); err != nil {
			return runtime.Mount{}, fmt.Errorf("scheduler: remove an earlier sign-in's home: %w", err)
		}
	}
	if err := os.MkdirAll(s.scratchRoot(), 0o755); err != nil {
		return runtime.Mount{}, fmt.Errorf("scheduler: create the scoped home: %w", err)
	}
	root, err := os.OpenRoot(s.scratchRoot())
	if err != nil {
		return runtime.Mount{}, fmt.Errorf("scheduler: create the scoped home: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err = root.MkdirAll(name, 0o700); err != nil {
		return runtime.Mount{}, fmt.Errorf("scheduler: create the scoped home: %w", err)
	}
	if info, statErr := root.Lstat(name); statErr != nil || !info.IsDir() {
		return runtime.Mount{}, fmt.Errorf("scheduler: %w: %s is not a directory to keep a home in: %v", ErrScopedSessions, filepath.Join(s.scratchRoot(), name), statErr)
	}
	if err = errors.Join(root.Chmod(name, 0o700), root.Lchown(name, u, g)); err != nil {
		return runtime.Mount{}, fmt.Errorf("scheduler: give the scoped home to the session's user: %w", err)
	}
	return runtime.Mount{HostPath: filepath.Join(s.scratchRoot(), name), ContainerPath: home}, nil
}

// scopedHomeMounts are the mounts of a scoped session or sign-in from the
// member home, with the conversation folders made where the home has none
// yet, so a first conversation is kept.
func (s *Scheduler) scopedHomeMounts(member domain.MemberID, scope homeScope, profile harness.Profile, homePath, home string) ([]runtime.Mount, error) {
	for _, rel := range profile.Conversations {
		if slices.Contains(scope.write, rel) {
			if err := s.cfg.Homes.PrepareLoginMountpoint(member, rel, true); err != nil {
				return nil, fmt.Errorf("scheduler: %w", err)
			}
		}
	}
	mounts, err := scope.exports(homePath, home)
	if err != nil {
		return nil, err
	}
	for i, m := range mounts {
		if info, statErr := os.Lstat(filepath.Join(homePath, m.Subpath)); statErr == nil && info.Mode().IsRegular() && !m.ReadOnly {
			mounts[i] = s.pinned(m)
		}
	}
	return mounts, nil
}

// terminalHidden are the paths of the member home at homePath that a scoped
// environment terminal never sees: every agent's login and account file,
// and the forge, SSH and GnuPG credentials a carried session's home hides.
func terminalHidden(homePath string) ([]string, error) {
	hidden, err := carry.HiddenHomePaths(homePath, "", nil)
	if err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	hidden = append(hidden, terminalCredentials...)
	for _, profile := range harness.Profiles() {
		logins, loginErr := profile.LoginPaths()
		if loginErr != nil {
			return nil, fmt.Errorf("scheduler: %w", loginErr)
		}
		for _, rel := range slices.Concat(logins, accountFiles(profile)) {
			if !slices.Contains(hidden, rel) {
				hidden = append(hidden, rel)
			}
		}
	}
	return hidden, nil
}
