package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// ErrScopedSessions refuses what --scoped-sessions does not offer.
var ErrScopedSessions = errors.New("scoped sessions")

const (
	signInScratchTag = "sign-in-"
	// scopedTerminalNotice tells a member what an open environment terminal
	// lets the machine it runs on reach.
	scopedTerminalNotice = "While this terminal is open, the machine it runs on can read and change your home files. Your agent logins and the credential files Cloudfield knows of are hidden from it. Other secrets in your home are not."
	// scopedTerminalMark starts the fingerprint of an environment terminal
	// planned with scoped sessions on.
	scopedTerminalMark = "scoped-"
	// scopedEmptiedNote starts the timeline note of a scoped start that
	// set variables empty, which ends with their names.
	scopedEmptiedNote = "This session started without these variables, which could hold a GitHub login a scoped session does not get: "
)

// homeScope is what a scoped session or sign-in sees of its member's home:
// write are the paths it writes through, read the roots it reads, and
// denied the paths it never sees, whatever lies above them. Every path is
// relative to the home. Nothing outside write and read is exported.
type homeScope struct {
	write, read, denied []string
	// covered are directories a disk of the session's own is mounted
	// over, which shows of the home only what the scope writes there.
	covered []string
	// isolated says the session is an Isolated one: of write it changes
	// only files, and reads a directory.
	isolated bool
}

func beneath(rel, dir string) bool { return strings.HasPrefix(rel, dir+"/") }

func (h homeScope) special(rel string) bool {
	return slices.ContainsFunc(slices.Concat(h.write, h.denied), func(p string) bool { return beneath(p, rel) })
}

// scopeFor is the scope of a session on profile, or with signIn the scope
// of a sign-in, which gets the agent's program and nothing else of the
// home. added says the session runs on an added login, mounted from
// outside the home: the home's own login is then no part of it. isolated
// says the session is an Isolated one, whose conversations stay in its own
// home. logins are the login paths of every agent the member can run, by
// name (agentLogins). An agent whose login is a forge login, or is kept
// where another agent or a tool keeps one, has no scope.
func scopeFor(profile harness.Profile, signIn, added, isolated bool, logins map[string][]string) (homeScope, error) {
	scope := homeScope{isolated: isolated}
	if profile.ForgeLogin {
		return scope, fmt.Errorf("scheduler: %w cannot run %s: its login is a GitHub login, which a scoped session never holds", ErrScopedSessions, profile.Name)
	}
	own, err := profile.LoginPaths()
	if err != nil {
		return scope, fmt.Errorf("scheduler: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(logins)) {
		if name != profile.Name {
			scope.denied = append(scope.denied, logins[name]...)
		}
	}
	scope.denied = append(scope.denied, terminalCredentials...)
	for _, w := range slices.Concat(own, profile.Conversations) {
		if slices.ContainsFunc(scope.denied, func(d string) bool { return d == w || beneath(d, w) || beneath(w, d) }) {
			return scope, fmt.Errorf("scheduler: %w: %s keeps ~/%s where another agent or tool keeps a login, so it cannot run with a scoped home", ErrScopedSessions, profile.Name, w)
		}
	}
	for _, other := range harness.Profiles() {
		scope.denied = append(scope.denied, accountFiles(other)...)
	}
	// The session's account file is a copy of its own.
	scope.denied = append(scope.denied, accountFiles(profile)...)
	scope.read = profile.BorrowRoots()
	if signIn || added {
		scope.denied = append(scope.denied, own...)
	}
	if signIn {
		return scope, nil
	}
	if !added {
		scope.write = slices.Clone(own)
	}
	if isolated {
		scope.denied = append(scope.denied, profile.Conversations...)
	} else {
		scope.write = append(scope.write, profile.Conversations...)
	}
	if root := profile.LocalRoot; root != "" && !path.IsAbs(root) {
		scope.read = append(scope.read, root)
	}
	for _, state := range profile.VMState {
		scope.covered = append(scope.covered, state.Dir)
	}
	return scope, nil
}

// agentLogins lists, by agent name, the login paths, relative to the home,
// of every agent member can run: the shipped ones, the server's own
// definitions and the ones member defined.
func (s *Scheduler) agentLogins(ctx context.Context, member domain.MemberID) (map[string][]string, error) {
	logins := map[string][]string{}
	add := func(name string, credentialPaths []string) error {
		rels, err := harness.Profile{Name: name, CredentialPaths: credentialPaths}.LoginPaths()
		if err != nil {
			return fmt.Errorf("scheduler: %w", err)
		}
		logins[name] = append(logins[name], rels...)
		return nil
	}
	for _, profile := range harness.Profiles() {
		if err := add(profile.Name, profile.CredentialPaths); err != nil {
			return nil, err
		}
	}
	for name, spec := range s.harnesses {
		if err := add(name, spec.CredentialPaths); err != nil {
			return nil, err
		}
	}
	rows, err := s.cfg.Store.ListHarnessDefinitions(ctx, member)
	if err != nil {
		return nil, fmt.Errorf("scheduler: list the member's agent definitions: %w", err)
	}
	for _, row := range rows {
		var def harness.Definition
		if err = json.Unmarshal(row.Definition, &def); err != nil {
			return nil, fmt.Errorf("scheduler: member harness definition %q: %w", row.Name, err)
		}
		if err = add(row.Name, def.CredentialPaths); err != nil {
			return nil, err
		}
	}
	return logins, nil
}

// exports lists the mounts of scope from the member home at homePath, each
// a subpath of it and none beneath another: a directory that holds a path
// the scope writes or denies is not exported whole but entry by entry. A
// symlink is never exported, and the file service follows none on the way
// to an export, so a name swapped for a link later leads nowhere. An
// Isolated scope reads a directory it would write.
func (h homeScope) exports(homePath, home string) ([]runtime.Mount, error) {
	root, err := os.OpenRoot(homePath)
	if err != nil {
		return nil, fmt.Errorf("scheduler: open the member home: %w", err)
	}
	defer func() { _ = root.Close() }()
	var mounts []runtime.Mount
	add := func(rel string, readOnly bool) {
		mounts = append(mounts, runtime.Mount{HostPath: homePath, Subpath: rel, ContainerPath: path.Join(home, rel), ReadOnly: readOnly, NoSymlinks: true})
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
		deniedBeneath := slices.ContainsFunc(h.denied, func(d string) bool { return beneath(d, rel) })
		if slices.Contains(h.write, rel) && (!info.IsDir() || !deniedBeneath) {
			add(rel, h.isolated && info.IsDir())
			return nil
		}
		if slices.Contains(h.covered, rel) {
			for _, w := range h.write {
				if beneath(w, rel) {
					if walkErr := walk(w); walkErr != nil {
						return walkErr
					}
				}
			}
			return nil
		}
		if !info.IsDir() || !h.special(rel) {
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
		if slices.ContainsFunc(h.write, func(w string) bool { return beneath(rel, w) }) {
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
		within := func(p string) bool { return rel == p || beneath(rel, p) }
		switch {
		case m.HostPath != homePath || rel == "":
		case slices.ContainsFunc(h.denied, func(d string) bool { return within(d) || beneath(d, rel) }):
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
	files := []string{ac.File, ac.Legacy, path.Join(ac.Dir, path.Base(ac.File)), path.Join(ac.Dir, memberhome.LoginBackups)}
	return slices.DeleteFunc(files, func(rel string) bool { return rel == "" })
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
		// A sign-in of the default login has no login id; a member runs
		// one sign-in at a time.
		name = signInScratchTag + cmp.Or(string(run.AccountLogin), string(run.MemberID))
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

// scopedOwnerLogin refuses a scoped session on a default login that is
// only a sign-in the agent keeps outside its login file (memberhome's
// OwnerLogin), which a scoped home never holds: the session would start
// signed out. A login file that cannot sign the agent in
// (signInFileProblem) is no login beside it.
func (s *Scheduler) scopedOwnerLogin(member domain.MemberID, profile harness.Profile) error {
	own, err := s.cfg.Homes.OwnerLogin(member, profile.Name)
	if err != nil || own == nil {
		return nil
	}
	paths, err := profile.LoginPaths()
	if err != nil {
		return fmt.Errorf("scheduler: %w", err)
	}
	problem, err := s.signInFileProblem(member, profile.Name, profile)
	if err != nil {
		return fmt.Errorf("scheduler: %w", err)
	}
	if problem != "" {
		paths = nil
	}
	for _, rel := range paths {
		_, pathErr := s.cfg.Homes.LoginPathIsDir(member, rel)
		if pathErr == nil {
			return nil
		}
		if !errors.Is(pathErr, fs.ErrNotExist) {
			return fmt.Errorf("scheduler: %w", pathErr)
		}
	}
	return fmt.Errorf("scheduler: %w cannot run %s on the Console sign-in in ~/%s, which is not the agent's login file. Add it as a login of its own: cloudfield agent login %s --as <name> --console", ErrScopedSessions, profile.Name, own.File, profile.Name)
}

// scopedGitConfigName is the file, beside a scoped session's home, that
// holds its copy of the member's ~/.gitconfig.
const scopedGitConfigName = "gitconfig"

// scopedHomeMounts are the mounts of a scoped session or sign-in from the
// member home, with the conversation folders made where the home has none
// yet, so a first conversation is kept. layer is the session's own home on
// the host, "" for a sign-in. A path the scope denies that has a second
// name refuses the start: an export could hold that name.
func (s *Scheduler) scopedHomeMounts(member domain.MemberID, scope homeScope, profile harness.Profile, homePath, home, layer string) ([]runtime.Mount, error) {
	root, err := os.OpenRoot(homePath)
	if err != nil {
		return nil, fmt.Errorf("scheduler: open the member home: %w", err)
	}
	defer func() { _ = root.Close() }()
	for _, rel := range scope.denied {
		if err = hideable(root, rel, false); err != nil {
			return nil, fmt.Errorf("scheduler: %w cannot start while a login this session does not get has another name: %w", ErrScopedSessions, err)
		}
	}
	for _, rel := range profile.Conversations {
		if slices.Contains(scope.write, rel) {
			if err = s.cfg.Homes.PrepareLoginMountpoint(member, rel, true); err != nil {
				return nil, fmt.Errorf("scheduler: %w", err)
			}
		}
	}
	mounts, err := scope.exports(homePath, home)
	if err != nil {
		return nil, err
	}
	if err = deniedOutsideMounts(scope.denied, mounts, homePath); err != nil {
		return nil, err
	}
	for i, m := range mounts {
		if info, statErr := os.Lstat(filepath.Join(homePath, m.Subpath)); statErr == nil && info.Mode().IsRegular() && !m.ReadOnly {
			mounts[i] = s.pinned(m)
		}
	}
	if layer == "" {
		return mounts, nil
	}
	config, err := scopedGitConfig(root, filepath.Dir(layer), home)
	if err != nil {
		return nil, err
	}
	return append(mounts, config...), nil
}

// deniedOutsideMounts refuses the start when a path in denied is a symlink,
// or lies beyond one, to a file or directory of the home at homePath that
// mounts export: the session would read the login under its other name,
// with no symlink on the way to it.
func deniedOutsideMounts(denied []string, mounts []runtime.Mount, homePath string) error {
	realHome, err := filepath.EvalSymlinks(homePath)
	if err != nil {
		return fmt.Errorf("scheduler: read the member home: %w", err)
	}
	for _, rel := range denied {
		target, evalErr := filepath.EvalSymlinks(filepath.Join(realHome, rel))
		if errors.Is(evalErr, fs.ErrNotExist) || errors.Is(evalErr, syscall.ENOTDIR) {
			continue
		}
		if evalErr != nil {
			return fmt.Errorf("scheduler: %w cannot start while it cannot read where ~/%s leads: %w", ErrScopedSessions, rel, evalErr)
		}
		at, relErr := filepath.Rel(realHome, target)
		if relErr != nil || !filepath.IsLocal(at) || at == rel {
			continue
		}
		for _, m := range mounts {
			if m.HostPath == homePath && (m.Subpath == at || beneath(at, m.Subpath) || beneath(m.Subpath, at)) {
				return fmt.Errorf("scheduler: %w cannot start while a login this session does not get has another name: ~/%s is a symlink to ~/%s", ErrScopedSessions, rel, at)
			}
		}
	}
	return nil
}

// scopedGitConfig mounts read-only, at ~/.gitconfig, a copy made now in
// dir of the ~/.gitconfig of the home in root, so nothing written to the
// member's file later reaches the session. A file that is a symlink, that
// gitConfigSecret reports or that cannot be read is not copied, and the
// session then has no global git configuration.
func scopedGitConfig(root *os.Root, dir, home string) ([]runtime.Mount, error) {
	var data []byte
	if info, err := root.Lstat(".gitconfig"); err == nil && info.Mode().IsRegular() {
		if data, err = readGitConfig(root, ".gitconfig"); err != nil || gitConfigSecret(data) {
			data = nil
		}
	}
	file := filepath.Join(dir, scopedGitConfigName)
	if data == nil {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("scheduler: remove the scoped session's git configuration: %w", err)
		}
		return nil, nil
	}
	if err := writeFileIn(dir, scopedGitConfigName, data); err != nil {
		return nil, fmt.Errorf("scheduler: write the scoped session's git configuration: %w", err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		return nil, fmt.Errorf("scheduler: write the scoped session's git configuration: %w", err)
	}
	return []runtime.Mount{{HostPath: file, ContainerPath: path.Join(home, ".gitconfig"), ReadOnly: true}}, nil
}
