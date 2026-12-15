package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// carriedGitFiles are the paths under a checkout's .git, beside its config
// and hooks, that make git run or follow something; ResetCarriedGit
// removes them.
var carriedGitFiles = []string{"commondir", "config.worktree", "info/attributes", "modules", "objects/info/alternates", "objects/info/http-alternates", "worktrees"}

// maxResetConfig is the largest configuration ResetCarriedGit lists the
// keys of; a larger one is named whole.
const maxResetConfig = 4 << 20

// VMCheckoutSettings are the git configuration steps the first boot of a
// VM checkout applies to its prepared clone, in order.
func VMCheckoutSettings(id guest.Checkout) [][]string {
	steps := [][]string{
		{"config", cfgBase, id.Base},
		{"config", cfgBranch, id.Branch},
		{"config", cfgWorkspace, id.Workspace},
	}
	if id.Origin != "" {
		steps = append(steps, []string{"remote", "set-url", "origin", id.Origin})
	}
	return steps
}

// freshSettings is the .git/config a new checkout of key's session gets
// with origin: a clone of the workspace repository, as a checkout's clone
// makes it, given checkoutSettings or, on a VM disk, VMCheckoutSettings.
func (e *Engine) freshSettings(ctx context.Context, key domain.RunID, meta runMeta, origin string) ([]byte, error) {
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(e.cfg.CheckoutsDir, "settings-*"+reopenStaging)
	if err != nil {
		return nil, fmt.Errorf("gitengine: make the git settings of session %s: %w", key, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	dir := filepath.Join(tmp, "checkout")
	if err = e.cloneRepo(ctx, meta.Workspace, dir, "--quiet", "--shared", "--no-checkout", repo, dir); err != nil {
		return nil, err
	}
	steps := checkoutSettings(meta, origin)
	if meta.VM {
		steps = VMCheckoutSettings(guest.Checkout{Base: meta.Base, Branch: meta.Branch, Workspace: string(meta.Workspace), Origin: origin})
	}
	if err = e.applySettings(ctx, key, dir, origin, steps); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, ".git", "config"))
}

// resetKept replaces the git settings of key's checkout on the server's
// disk with origin's (ResetCarriedGit), once for the confined sandbox
// after, and records what it removed until TakeCheckoutReset reads it.
func (e *Engine) resetKept(ctx context.Context, key domain.RunID, checkout, origin, after string) error {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return err
	}
	if meta.ResetAfter == after {
		return nil
	}
	fresh, err := e.freshSettings(ctx, key, meta, origin)
	if err != nil {
		return err
	}
	removed, err := ResetCarriedGit(checkout, meta.Base, fresh, func(args ...string) (string, error) { return e.git(ctx, "", args...) })
	if err != nil {
		return fmt.Errorf("gitengine: reset the git settings of session %s: %w", key, err)
	}
	meta.ResetAfter, meta.ResetRemoved = after, removed
	return e.writeRunMeta(key, meta)
}

// CheckoutReset records that the boot of key's VM checkout put its
// ResetSettings in place and removed removed.
func (e *Engine) CheckoutReset(key domain.RunID, removed []string) error {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return err
	}
	meta.ResetSettings, meta.ResetRemoved = "", removed
	return e.writeRunMeta(key, meta)
}

// TakeCheckoutReset returns what the last reset of key's checkout removed
// and forgets it, so it is noted once.
func (e *Engine) TakeCheckoutReset(key domain.RunID) ([]string, error) {
	meta, err := e.readRunMeta(key)
	if errors.Is(err, ErrRunMetadataNotFound) {
		return nil, nil
	}
	if err != nil || len(meta.ResetRemoved) == 0 {
		return nil, err
	}
	removed := meta.ResetRemoved
	meta.ResetRemoved = nil
	return removed, e.writeRunMeta(key, meta)
}

// ResetCarriedGit replaces the git configuration of the checkout at dir
// with fresh, the configuration a new checkout gets, and removes the hooks
// other than git's samples and carriedGitFiles: what a confined sandbox
// may have written there that git would run or follow. It opens nothing
// through a symlink and removes nothing outside .git; a symlink in the way
// is removed in its place. The configuration is replaced whole, by a
// rename. It returns, sorted, the keys whose values it replaced and the
// paths it removed, never a value; git lists configuration keys. Last
// comes LFSConfigChanged when the work tree's .lfsconfig is new or differs
// from base's; the work tree is left as it is.
func ResetCarriedGit(dir, base string, fresh []byte, git func(args ...string) (string, error)) ([]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	gitRoot, err := rootfs.OpenRoot(root, ".git")
	if err != nil {
		return nil, err
	}
	defer func() { _ = gitRoot.Close() }()
	owner, err := gitRoot.Stat(".")
	if err != nil {
		return nil, err
	}
	st, _ := owner.Sys().(*syscall.Stat_t)
	changed, err := changedKeys(gitRoot, fresh, git)
	if err != nil {
		return nil, err
	}
	if err = replaceConfig(gitRoot, fresh, st); err != nil {
		return nil, err
	}
	removed, err := removeHooks(gitRoot, st)
	if err != nil {
		return nil, err
	}
	for _, rel := range carriedGitFiles {
		gone, removeErr := removeUnder(gitRoot, rel)
		if removeErr != nil {
			return nil, removeErr
		}
		if gone != "" {
			removed = append(removed, gone)
		}
	}
	for i, rel := range removed {
		removed[i] = ".git/" + rel
	}
	slices.Sort(removed)
	removed = append(changed, removed...)
	if lfsConfigChanged(root, dir, base, git) {
		removed = append(removed, LFSConfigChanged)
	}
	return removed, nil
}

// LFSConfigChanged names, in what ResetCarriedGit returns, a work-tree
// .lfsconfig that is new or differs from the base commit's: git-lfs reads
// it as settings.
const LFSConfigChanged = ".lfsconfig in the work tree differs from the base commit"

// lfsConfigChanged reports whether the .lfsconfig in root, the work tree
// of the checkout at dir, is new, is not a plain readable file, or differs
// from base's.
func lfsConfigChanged(root *os.Root, dir, base string, git func(args ...string) (string, error)) bool {
	var tree []byte
	f, err := rootfs.Open(root, ".lfsconfig")
	if err == nil {
		tree, err = io.ReadAll(io.LimitReader(f, maxResetConfig+1))
		_ = f.Close()
	}
	inTree := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return true
	}
	committed, gitErr := git("-c", "safe.directory="+dir, "-C", dir, "cat-file", "blob", base+":.lfsconfig")
	inBase := gitErr == nil
	return inTree != inBase || strings.TrimSpace(string(tree)) != strings.TrimSpace(committed)
}

// changedKeys are the keys of the configuration in gitRoot whose values
// differ from fresh's, or ".git/config" alone when git cannot list it.
func changedKeys(gitRoot *os.Root, fresh []byte, git func(args ...string) (string, error)) ([]string, error) {
	after, err := configValues(fresh, git)
	if err != nil {
		return nil, fmt.Errorf("list the new git settings: %w", err)
	}
	before, listed := oldValues(gitRoot, git)
	if !listed {
		return []string{".git/config"}, nil
	}
	var keys []string
	for key, values := range before {
		if !slices.Equal(values, after[key]) {
			keys = append(keys, keyName(key))
		}
	}
	for key := range after {
		if _, ok := before[key]; !ok {
			keys = append(keys, keyName(key))
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys), nil
}

// keyName is key with a subsection that is not a plain name, such as the
// URL of url.<base>.insteadOf, shown as "*": a subsection can hold a
// value.
func keyName(key string) string {
	first, last := strings.IndexByte(key, '.'), strings.LastIndexByte(key, '.')
	if first == last || strings.Trim(key[first+1:last], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") == "" {
		return key
	}
	return key[:first] + ".*" + key[last:]
}

// oldValues are the values of gitRoot's configuration, none for a missing
// one; listed is false for one that is not a plain file, is larger than
// maxResetConfig, or git cannot read.
func oldValues(gitRoot *os.Root, git func(args ...string) (string, error)) (values map[string][]string, listed bool) {
	f, err := rootfs.Open(gitRoot, "config")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	old, err := io.ReadAll(io.LimitReader(f, maxResetConfig+1))
	_ = f.Close()
	if err != nil || len(old) > maxResetConfig {
		return nil, false
	}
	values, err = configValues(old, git)
	return values, err == nil
}

// configValues lists the values of each key of the configuration text,
// read by git with no include followed, outside any repository.
func configValues(text []byte, git func(args ...string) (string, error)) (map[string][]string, error) {
	f, err := os.CreateTemp("", "cloudfield-settings-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(text)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err != nil {
		return nil, err
	}
	out, err := git("-C", "/", "config", "--file", f.Name(), "--no-includes", "--null", "--list")
	if err != nil {
		return nil, err
	}
	values := map[string][]string{}
	for entry := range strings.SplitSeq(out, "\x00") {
		if entry == "" {
			continue
		}
		key, value, _ := strings.Cut(entry, "\n")
		values[key] = append(values[key], value)
	}
	return values, nil
}

// replaceConfig writes fresh as gitRoot's config through a new file,
// owned as gitRoot is, renamed over the old one.
func replaceConfig(gitRoot *os.Root, fresh []byte, owner *syscall.Stat_t) error {
	const next = "config.cloudfield-new"
	if err := gitRoot.Remove(next); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := gitRoot.OpenFile(next, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(fresh)
	if err == nil && owner != nil {
		err = f.Chown(int(owner.Uid), int(owner.Gid))
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = gitRoot.Rename(next, "config")
	}
	if err != nil {
		_ = gitRoot.Remove(next)
		return fmt.Errorf("write the new git settings: %w", err)
	}
	return nil
}

// removeHooks removes each hook in gitRoot's hooks directory other than
// git's samples, which git never runs, and puts a directory in place of a
// hooks path that is not one. It returns the paths removed.
func removeHooks(gitRoot *os.Root, owner *syscall.Stat_t) ([]string, error) {
	info, err := gitRoot.Lstat("hooks")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if err = gitRoot.Remove("hooks"); err != nil {
			return nil, err
		}
		if err = gitRoot.Mkdir("hooks", 0o755); err != nil {
			return nil, err
		}
		if owner != nil {
			if err = gitRoot.Lchown("hooks", int(owner.Uid), int(owner.Gid)); err != nil {
				return nil, err
			}
		}
		return []string{"hooks"}, nil
	}
	hooks, err := rootfs.OpenRoot(gitRoot, "hooks")
	if err != nil {
		return nil, err
	}
	defer func() { _ = hooks.Close() }()
	f, err := hooks.Open(".")
	if err != nil {
		return nil, err
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sample") && e.Type().IsRegular() {
			continue
		}
		if err = hooks.RemoveAll(e.Name()); err != nil {
			return nil, err
		}
		removed = append(removed, "hooks/"+e.Name())
	}
	return removed, nil
}

// removeUnder removes rel beneath gitRoot. A directory on the way that is
// a symlink or another file is removed in its place, and nothing is
// followed. It returns the path removed, or "" when there was none.
func removeUnder(gitRoot *os.Root, rel string) (string, error) {
	parts := strings.Split(rel, "/")
	for i := range parts {
		at := path.Join(parts[:i+1]...)
		info, err := gitRoot.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if i == len(parts)-1 {
			return at, gitRoot.RemoveAll(at)
		}
		if !info.IsDir() {
			return at, gitRoot.Remove(at)
		}
	}
	return "", nil
}
