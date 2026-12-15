package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A carried sandbox's home is an overlay over an empty directory: it holds
// the agent's login files, written through, the agent's install, read-only,
// its own copy of the agent's account settings and a git configuration
// holding the member's identity and signing settings. Nothing else of the
// member home is in it.
const (
	carriedEmptyDirName   = "home-empty"
	carriedInstallPrefix  = "install-"
	carriedGitConfigName  = "gitconfig"
	carriedAccountDirName = "carried-account"
	carriedBin            = ".local/bin"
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

// carriedEmptyDir is the empty directory a carried home's overlay has for
// its lower layer.
func (s *Scheduler) carriedEmptyDir(run domain.RunID) (string, error) {
	dir := filepath.Join(s.scratchRoot(), string(run), carriedEmptyDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("scheduler: create the carried home's lower layer: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("scheduler: read the carried home's lower layer: %w", err)
	}
	if len(entries) > 0 {
		return "", fmt.Errorf("scheduler: the carried home's lower layer %s is not empty", dir)
	}
	return dir, nil
}

// linkCarriedInstall links profile's install, from the member home at
// homePath, into a new directory of run's scratch, which the run's next
// carried sandbox mounts read-only. It is reason.InstallLink when the
// install cannot be linked: the home and the scratch directory are on
// different filesystems, or a symlink stands at or on the way to an install
// directory.
func (s *Scheduler) linkCarriedInstall(run domain.RunID, homePath string, profile harness.Profile) (reason.Reason, error) {
	dir := filepath.Join(s.scratchRoot(), string(run), carriedInstallPrefix+strconv.FormatInt(time.Now().UnixNano(), 10))
	err := linkTree(homePath, dir, carriedInstall(profile), s.link())
	if err == nil {
		_, err = installMountRels(dir, profile)
	}
	if err == nil {
		return "", nil
	}
	if removeErr := os.RemoveAll(dir); removeErr != nil {
		return "", errors.Join(err, removeErr)
	}
	if errors.Is(err, errInstallUnlinkable) {
		slog.Warn("scheduler: link the agent's install into the carried session's home", "run", run, "error", err)
		return reason.InstallLink, nil
	}
	return "", fmt.Errorf("scheduler: link the agent's install into the carried session's home: %w", err)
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
// none links one from the member home at homePath.
func (s *Scheduler) carriedInstallMounts(run domain.RunID, homePath, home string, profile harness.Profile) ([]runtime.Mount, error) {
	runDir := filepath.Join(s.scratchRoot(), string(run))
	entries, err := os.ReadDir(runDir)
	if err != nil {
		return nil, fmt.Errorf("scheduler: read the session's scratch directory: %w", err)
	}
	var linked []int64
	for _, e := range entries {
		if n, ok := strings.CutPrefix(e.Name(), carriedInstallPrefix); ok {
			if at, err := strconv.ParseInt(n, 10, 64); err == nil {
				linked = append(linked, at)
			}
		}
	}
	if len(linked) == 0 {
		at := time.Now().UnixNano()
		if err := linkTree(homePath, filepath.Join(runDir, carriedInstallPrefix+strconv.FormatInt(at, 10)), carriedInstall(profile), s.link()); err != nil {
			return nil, fmt.Errorf("scheduler: link the agent's install into the carried session's home: %w", err)
		}
		linked = append(linked, at)
	}
	slices.Sort(linked)
	for _, old := range linked[:len(linked)-1] {
		if err := os.RemoveAll(filepath.Join(runDir, carriedInstallPrefix+strconv.FormatInt(old, 10))); err != nil {
			return nil, fmt.Errorf("scheduler: remove an earlier link of the agent's install: %w", err)
		}
	}
	dir := filepath.Join(runDir, carriedInstallPrefix+strconv.FormatInt(linked[len(linked)-1], 10))
	rels, err := installMountRels(dir, profile)
	if err != nil {
		return nil, fmt.Errorf("scheduler: mount the agent's install in the carried session's home: %w", err)
	}
	mounts := make([]runtime.Mount, 0, len(rels))
	for _, rel := range rels {
		mounts = append(mounts, runtime.Mount{HostPath: dir, Subpath: rel, ContainerPath: path.Join(home, rel), ReadOnly: true})
	}
	return mounts, nil
}

// carriedHomeMounts are the mounts a carried home holds besides the
// agent's login files: the install linkCarriedInstall linked, the git
// configuration, and the session's own copy of the agent's account settings,
// which env then points the agent at.
func (s *Scheduler) carriedHomeMounts(run *domain.Run, member *domain.Member, profile harness.Profile, homePath, home string, env map[string]string) ([]runtime.Mount, error) {
	mounts, err := s.carriedInstallMounts(run.ID, homePath, home, profile)
	if err != nil {
		return nil, err
	}
	git, err := s.carriedGitConfig(run.ID, member, home)
	if err != nil {
		return nil, err
	}
	mounts = append(mounts, git)
	if ac := profile.AccountConfig; ac != nil {
		data, err := json.Marshal(profile.BorrowedState[ac.File])
		if err != nil {
			return nil, fmt.Errorf("scheduler: write the carried session's ~/%s: %w", ac.File, err)
		}
		dir := filepath.Join(s.scratchRoot(), string(run.ID), carriedAccountDirName)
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
	dir := filepath.Join(s.scratchRoot(), string(run))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return runtime.Mount{}, fmt.Errorf("scheduler: create the session's scratch directory: %w", err)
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
