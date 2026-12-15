package scheduler

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A carried sandbox's home is an overlay over a directory holding no file:
// it holds the agent's login files, written through, the agent's install,
// read-only, its own copy of the agent's account settings and a git
// configuration holding the member's identity and signing settings.
// Nothing else of the member home is in it.
const (
	carriedEmptyDirName    = "home-empty"
	carriedUpperName       = "home-carried"
	carriedInstallPrefix   = "install-"
	carriedGitConfigName   = "gitconfig"
	carriedAccountDirName  = "carried-account"
	carriedSettingsDirName = "carried-settings"
	carriedLoginsDirName   = "carried-logins"
	// carriedScratchSuffix ends the name of the directory, beside a run's
	// scratch directory, that holds what its carried starts make: no
	// sandbox that is not confined binds it.
	carriedScratchSuffix = ".carried"
	maxSettingsBytes     = 1 << 20
	carriedBin           = ".local/bin"
)

// carriedInstall lists the home-relative paths of profile's install a
// carried home holds: its install directories, its npm package and its ACP
// adapter's, and the launchers in ~/.local/bin that point into them.
func carriedInstall(profile harness.Profile) []string {
	rels := slices.Clone(profile.InstallPaths)
	var bins []string
	if len(profile.TUIArgs) > 0 && !strings.Contains(profile.TUIArgs[0], "/") {
		bins = append(bins, profile.TUIArgs[0])
	}
	if profile.NPMPackage != "" {
		rels = append(rels, path.Join(".local/lib/node_modules", profile.NPMPackage))
	}
	if acp := profile.ACPInstall; acp != nil {
		rels = append(rels, path.Join(".local/lib/node_modules", acp.Package))
		bins = append(bins, acp.Binary)
	}
	for _, bin := range bins {
		rels = append(rels, path.Join(carriedBin, bin))
	}
	slices.Sort(rels)
	return slices.Compact(rels)
}

// carriedInstallHome is the home a carried start of run links profile's
// install from: the one admission finds the agent in, the launcher's or
// the account owner's, else the launcher's.
func (s *Scheduler) carriedInstallHome(run *domain.Run, profile harness.Profile) (string, error) {
	if s.cfg.Homes == nil {
		return "", nil
	}
	installation := runLauncher(run)
	if len(profile.TUIArgs) > 0 {
		found, err := s.cfg.Homes.Installation(installation, run.AccountMember(), profile.TUIArgs[0], profile.InstallPaths)
		if err != nil {
			return "", fmt.Errorf("scheduler: find %s: %w", profile.TUIArgs[0], err)
		}
		installation = cmp.Or(found, installation)
	}
	home, err := s.cfg.Homes.Path(installation)
	if err != nil {
		return "", fmt.Errorf("scheduler: %w", err)
	}
	return home, nil
}

// carriedDir is the directory of what run's carried starts make.
func (s *Scheduler) carriedDir(run domain.RunID) string {
	return filepath.Join(s.scratchRoot(), string(run)+carriedScratchSuffix)
}

// carriedEmptyDir is the directory a carried home's overlay has for its
// lower layer, emptied at each start; fillCarriedLower adds directories.
func (s *Scheduler) carriedEmptyDir(run domain.RunID) (string, error) {
	dir := filepath.Join(s.carriedDir(run), carriedEmptyDirName)
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("scheduler: clear the carried home's lower layer: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("scheduler: create the carried home's lower layer: %w", err)
	}
	return dir, nil
}

// fillCarriedLower creates in the carried home's lower layer at lower each
// directory on the way to a mount under the sandbox home, and each
// writable directory a mount covers, so the runtime creates none of them
// as root and the ownership pass gives them to the session's user. It
// writes no file.
func fillCarriedLower(lower, home string, mounts []runtime.Mount) error {
	for _, m := range mounts {
		rel, ok := strings.CutPrefix(m.ContainerPath, home+"/")
		if !ok {
			continue
		}
		dir := path.Dir(rel)
		if !m.ReadOnly {
			if info, err := os.Stat(filepath.Join(m.HostPath, m.Subpath)); err == nil && info.IsDir() {
				dir = rel
			}
		}
		if dir == "." {
			continue
		}
		if err := os.MkdirAll(filepath.Join(lower, filepath.FromSlash(dir)), 0o755); err != nil {
			return fmt.Errorf("scheduler: create ~/%s in the carried home: %w", dir, err)
		}
	}
	return nil
}

// linkCarriedInstall links profile's install, from the member home at
// homePath, into a new directory of run's scratch, which the run's next
// carried sandbox mounts read-only. It is reason.InstallLink when the
// install cannot be linked: the home and the scratch directory are on
// different filesystems, or a symlink stands at or on the way to an install
// directory.
func (s *Scheduler) linkCarriedInstall(run domain.RunID, homePath string, profile harness.Profile) (reason.Reason, string, error) {
	dir := filepath.Join(s.carriedDir(run), carriedInstallPrefix+strconv.FormatInt(time.Now().UnixNano(), 10))
	err := linkTree(homePath, dir, carriedInstall(profile), s.link())
	if err == nil {
		_, err = installMountRels(dir, profile)
	}
	if err == nil {
		return "", "", nil
	}
	if removeErr := os.RemoveAll(dir); removeErr != nil {
		return "", "", errors.Join(err, removeErr)
	}
	if errors.Is(err, errInstallUnlinkable) {
		return reason.InstallLink, "Detail: " + err.Error(), nil
	}
	return "", "", fmt.Errorf("scheduler: link the agent's install into the carried session's home: %w", err)
}

// installMountRels are the home-relative paths of the install linked at dir
// a carried home mounts: each install directory or file there, and
// ~/.local/bin, which holds only the launchers. A launcher may be a
// symlink; an install directory that is one is errInstallUnlinkable.
func installMountRels(dir string, profile harness.Profile) ([]string, error) {
	var rels []string
	for _, rel := range carriedInstall(profile) {
		if path.Dir(rel) == carriedBin {
			continue
		}
		info, err := os.Lstat(filepath.Join(dir, rel))
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			return nil, err
		case info.Mode()&os.ModeSymlink != 0:
			return nil, fmt.Errorf("%w: ~/%s is a symlink", errInstallUnlinkable, rel)
		}
		rels = append(rels, rel)
	}
	if _, err := os.Lstat(filepath.Join(dir, carriedBin)); err == nil {
		rels = append(rels, carriedBin)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return rels, nil
}

// carriedInstallMounts mounts, read-only, the install linkCarriedInstall
// linked last for run, and removes the ones it linked before. A run with
// none links one from the home at homePath, or has none when homePath is
// "".
func (s *Scheduler) carriedInstallMounts(run domain.RunID, homePath, home string, profile harness.Profile) ([]runtime.Mount, error) {
	runDir := s.carriedDir(run)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return nil, fmt.Errorf("scheduler: create the carried session's directory: %w", err)
	}
	entries, err := os.ReadDir(runDir)
	if err != nil {
		return nil, fmt.Errorf("scheduler: read the carried session's directory: %w", err)
	}
	var linked []int64
	for _, e := range entries {
		if n, ok := strings.CutPrefix(e.Name(), carriedInstallPrefix); ok {
			if at, parseErr := strconv.ParseInt(n, 10, 64); parseErr == nil {
				linked = append(linked, at)
			}
		}
	}
	if len(linked) == 0 && homePath == "" {
		return nil, nil
	}
	if len(linked) == 0 {
		at := time.Now().UnixNano()
		if linkErr := linkTree(homePath, filepath.Join(runDir, carriedInstallPrefix+strconv.FormatInt(at, 10)), carriedInstall(profile), s.link()); linkErr != nil {
			return nil, fmt.Errorf("scheduler: link the agent's install into the carried session's home: %w", linkErr)
		}
		linked = append(linked, at)
	}
	slices.Sort(linked)
	for _, old := range linked[:len(linked)-1] {
		if removeErr := os.RemoveAll(filepath.Join(runDir, carriedInstallPrefix+strconv.FormatInt(old, 10))); removeErr != nil {
			return nil, fmt.Errorf("scheduler: remove an earlier link of the agent's install: %w", removeErr)
		}
	}
	dir := filepath.Join(runDir, carriedInstallPrefix+strconv.FormatInt(linked[len(linked)-1], 10))
	rels, err := installMountRels(dir, profile)
	if err != nil {
		return nil, fmt.Errorf("scheduler: mount the agent's install in the carried session's home: %w", err)
	}
	mounts := make([]runtime.Mount, 0, len(rels))
	for _, rel := range rels {
		mounts = append(mounts, runtime.Mount{HostPath: filepath.Join(dir, filepath.FromSlash(rel)), ContainerPath: path.Join(home, rel), ReadOnly: true})
	}
	return mounts, nil
}

// carriedLoginUse is how a carried home holds each login file that an
// ordinary session's agent reads as its environment or as settings that
// can run a command, so the confined sandbox never writes the member's
// real file: read-only where the agent only reads it, or a copy made at
// each carried start where the agent writes refreshed tokens to it. Pi
// runs an api_key value that starts with "!" as a shell command; older
// opencode releases read well-known entries in auth.json that fetch
// config. Every other login file holds only tokens and is written
// through, so a refresh reaches the member's later sessions.
var carriedLoginUse = map[string]map[string]carriedLogin{
	"gemini":   {".gemini/.env": carriedLoginReadOnly},
	"pi":       {".pi/agent/auth.json": carriedLoginCopy},
	"opencode": {".local/share/opencode/auth.json": carriedLoginCopy},
}

type carriedLogin int

const (
	carriedLoginReadOnly carriedLogin = iota + 1
	carriedLoginCopy
)

// carriedLogins makes each mount of profile's login files under home
// that carriedLoginUse names read-only, or a mount of a copy made now in
// run's scratch directory.
func (s *Scheduler) carriedLogins(run domain.RunID, profile harness.Profile, home string, mounts []runtime.Mount) error {
	for i, m := range mounts {
		rel, ok := strings.CutPrefix(m.ContainerPath, home+"/")
		if !ok {
			continue
		}
		switch carriedLoginUse[profile.Name][rel] {
		case carriedLoginReadOnly:
			mounts[i].ReadOnly = true
		case carriedLoginCopy:
			data, err := readLoginFile(m)
			if err != nil {
				return fmt.Errorf("scheduler: copy ~/%s into the carried session: %w", rel, err)
			}
			dir := filepath.Join(s.carriedDir(run), carriedLoginsDirName, profile.Name)
			if err = os.MkdirAll(dir, 0o700); err != nil {
				return fmt.Errorf("scheduler: copy ~/%s into the carried session: %w", rel, err)
			}
			if err = writeFileIn(dir, path.Base(rel), data); err != nil {
				return fmt.Errorf("scheduler: copy ~/%s into the carried session: %w", rel, err)
			}
			mounts[i] = runtime.Mount{HostPath: filepath.Join(dir, path.Base(rel)), ContainerPath: m.ContainerPath}
		}
	}
	return nil
}

// readLoginFile reads the regular file login mounts, following no
// symlink, at most maxSettingsBytes.
func readLoginFile(login runtime.Mount) ([]byte, error) {
	dir, name := login.HostPath, login.Subpath
	if name == "" {
		dir, name = filepath.Dir(dir), filepath.Base(dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := rootfs.Open(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if info, statErr := f.Stat(); statErr != nil || !info.Mode().IsRegular() {
		return nil, cmp.Or(statErr, errors.New("not a regular file"))
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if err == nil && len(data) > maxSettingsBytes {
		err = errors.New("larger than 1 MiB")
	}
	return data, err
}

// removeCarriedInstalls removes the installs a carried start of run
// linked, in its carried directory or, from before that directory, in its
// scratch directory, so a sandbox that is not confined never has a hard
// link to an install.
func (s *Scheduler) removeCarriedInstalls(run domain.RunID) error {
	for _, dir := range []string{s.carriedDir(run), filepath.Join(s.scratchRoot(), string(run))} {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("scheduler: read the session's scratch directory: %w", err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), carriedInstallPrefix) {
				if err = os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
					return fmt.Errorf("scheduler: remove a link of the agent's install: %w", err)
				}
			}
		}
	}
	return nil
}

// carriedHomeMounts are the mounts a carried home holds besides the
// agent's login files: the install linkCarriedInstall linked, the git
// configuration, and the session's own copy of the agent's account settings,
// which env then points the agent at.
func (s *Scheduler) carriedHomeMounts(run *domain.Run, member *domain.Member, profile harness.Profile, home string, env map[string]string) ([]runtime.Mount, error) {
	installHome, err := s.carriedInstallHome(run, profile)
	if err != nil {
		return nil, err
	}
	mounts, err := s.carriedInstallMounts(run.ID, installHome, home, profile)
	if err != nil {
		return nil, err
	}
	git, err := s.carriedGitConfig(run.ID, member, home)
	if err != nil {
		return nil, err
	}
	mounts = append(mounts, git)
	settings, err := s.carriedSettingsMount(run, profile, home)
	if err != nil {
		return nil, err
	}
	mounts = append(mounts, settings...)
	if ac := profile.AccountConfig; ac != nil {
		data, err := json.Marshal(profile.BorrowedState[ac.File])
		if err != nil {
			return nil, fmt.Errorf("scheduler: write the carried session's ~/%s: %w", ac.File, err)
		}
		dir := filepath.Join(s.carriedDir(run.ID), carriedAccountDirName)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("scheduler: create the carried session's account config directory: %w", err)
		}
		name := path.Base(ac.File)
		if err := writeFileIn(dir, name, data); err != nil {
			return nil, fmt.Errorf("scheduler: write the carried session's ~/%s: %w", path.Join(ac.Dir, name), err)
		}
		mounts = append(mounts, runtime.Mount{HostPath: filepath.Join(dir, name), ContainerPath: path.Join(home, ac.Dir, name)})
		env[ac.Env] = path.Join(home, ac.Dir)
	}
	return mounts, nil
}

// carriedSetting is the one key of an agent's settings file a carried
// home holds a copy of, from the account's own file. Gemini CLI reads the
// kind of sign-in from it (docs/harnesses.md).
var carriedSetting = map[string]carriedSettingKey{
	"gemini": {".gemini/settings.json", []string{"security", "auth", "selectedType"}},
}

type carriedSettingKey struct {
	file string
	key  []string
}

// settingName is a value carriedSetting copies: a name, not text.
var settingName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// carriedSettingValue is the value setting's key has in the settings file
// of the home at homePath, or "" when the file or key is absent. A file
// that cannot be read or parsed, or a value that is not a name, is an
// error.
func carriedSettingValue(homePath string, setting carriedSettingKey) (string, error) {
	root, err := os.OpenRoot(homePath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("open the home: %w", err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(setting.file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read ~/%s: %w", setting.file, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if err != nil || len(data) > maxSettingsBytes {
		return "", fmt.Errorf("read ~/%s: %w", setting.file, cmp.Or(err, errors.New("larger than 1 MiB")))
	}
	var doc any
	if err = json.Unmarshal(data, &doc); err != nil {
		return "", fmt.Errorf("read ~/%s: %w", setting.file, err)
	}
	for _, k := range setting.key {
		obj, isObj := doc.(map[string]any)
		if !isObj {
			return "", nil
		}
		var ok bool
		if doc, ok = obj[k]; !ok {
			return "", nil
		}
	}
	value, isString := doc.(string)
	if !isString || !settingName.MatchString(value) {
		return "", fmt.Errorf("~/%s sets %s to a value that is not a name", setting.file, strings.Join(setting.key, "."))
	}
	return value, nil
}

// writeCarriedSetting writes, for profile's agent, the settings file a
// carried start of run mounts: only carriedSetting's key, as the account's
// file sets it. It is reason.LoginSettings when the account's file cannot
// be read, and writes nothing when the file or key is absent.
func (s *Scheduler) writeCarriedSetting(run *domain.Run, profile harness.Profile) (reason.Reason, string, error) {
	setting, ok := carriedSetting[profile.Name]
	if !ok || s.cfg.Homes == nil {
		return "", "", nil
	}
	accountHome, err := s.cfg.Homes.Path(run.AccountMember())
	if err != nil {
		return "", "", fmt.Errorf("scheduler: %w", err)
	}
	value, err := carriedSettingValue(accountHome, setting)
	if err != nil {
		return reason.LoginSettings, "Detail: " + err.Error(), nil
	}
	dir := filepath.Join(s.carriedDir(run.ID), carriedSettingsDirName)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("scheduler: create the carried session's settings directory: %w", err)
	}
	name := path.Base(setting.file)
	if value == "" {
		if err = os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", "", fmt.Errorf("scheduler: remove the carried session's ~/%s: %w", setting.file, err)
		}
		return "", "", nil
	}
	var copied any = value
	for i := len(setting.key) - 1; i >= 0; i-- {
		copied = map[string]any{setting.key[i]: copied}
	}
	out, err := json.Marshal(copied)
	if err != nil {
		return "", "", fmt.Errorf("scheduler: write the carried session's ~/%s: %w", setting.file, err)
	}
	if err = writeFileIn(dir, name, out); err != nil {
		return "", "", fmt.Errorf("scheduler: write the carried session's ~/%s: %w", setting.file, err)
	}
	return "", "", nil
}

// carriedSettingsMount mounts the settings file writeCarriedSetting wrote
// for run at the file's path; none when it wrote none.
func (s *Scheduler) carriedSettingsMount(run *domain.Run, profile harness.Profile, home string) ([]runtime.Mount, error) {
	setting, ok := carriedSetting[profile.Name]
	if !ok {
		return nil, nil
	}
	file := filepath.Join(s.carriedDir(run.ID), carriedSettingsDirName, path.Base(setting.file))
	if _, err := os.Lstat(file); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("scheduler: read the carried session's ~/%s: %w", setting.file, err)
	}
	return []runtime.Mount{{HostPath: file, ContainerPath: path.Join(home, setting.file)}}, nil
}

// withoutAccountConfig drops from an added login's mounts its copy of the
// agent's account settings, of which a carried home holds its own.
func withoutAccountConfig(mounts []runtime.Mount, profile harness.Profile, home string) []runtime.Mount {
	ac := profile.AccountConfig
	if ac == nil {
		return mounts
	}
	return slices.DeleteFunc(mounts, func(m runtime.Mount) bool {
		return m.ContainerPath == path.Join(home, ac.Dir, path.Base(ac.File)) || m.ContainerPath == path.Join(home, ac.Legacy)
	})
}

// carriedGitConfig writes run's git configuration, the member's identity
// and, when the member has a signing key, the settings that sign with it,
// and mounts it read-only at ~/.gitconfig.
func (s *Scheduler) carriedGitConfig(run domain.RunID, member *domain.Member, home string) (runtime.Mount, error) {
	id := member.GitIdentity()
	var b strings.Builder
	fmt.Fprintf(&b, "[user]\n\tname = %s\n\temail = %s\n", gitQuote(id.Name), gitQuote(id.Email))
	if s.cfg.Signing != nil {
		line, err := s.cfg.Signing.PublicLine(member.ID)
		if err != nil {
			return runtime.Mount{}, fmt.Errorf("scheduler: %w", err)
		}
		if line != "" {
			fmt.Fprintf(&b, "\tsigningkey = %s\n[gpg]\n\tformat = ssh\n[commit]\n\tgpgsign = true\n", gitQuote("key::"+line))
		}
	}
	dir := s.carriedDir(run)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return runtime.Mount{}, fmt.Errorf("scheduler: create the carried session's directory: %w", err)
	}
	if err := writeFileIn(dir, carriedGitConfigName, []byte(b.String())); err != nil {
		return runtime.Mount{}, fmt.Errorf("scheduler: write the carried session's git configuration: %w", err)
	}
	if err := os.Chmod(filepath.Join(dir, carriedGitConfigName), 0o644); err != nil {
		return runtime.Mount{}, fmt.Errorf("scheduler: write the carried session's git configuration: %w", err)
	}
	return runtime.Mount{HostPath: filepath.Join(dir, carriedGitConfigName), ContainerPath: path.Join(home, ".gitconfig"), ReadOnly: true}, nil
}

// gitQuote writes v as a double-quoted git configuration value.
func gitQuote(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`).Replace(v) + `"`
}
