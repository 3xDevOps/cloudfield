package gitengine

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// maxResetConfig is the largest configuration ResetCarriedGit lists the
// keys of; a larger one is named whole.
const maxResetConfig = 4 << 20

// ResetGit runs git with input on its standard input and returns its
// standard output: in the checkout when inCheckout is true, and outside
// any repository otherwise.
type ResetGit func(inCheckout bool, input []byte, args ...string) (string, error)

// resetGitTimeout bounds each git call of a reset.
var resetGitTimeout = 2 * time.Minute

// ResetGitCall runs run, one git call of a reset with args, under a
// context that ends after resetGitTimeout, so a call that blocks, such as
// on a FIFO the carried session left in .git, fails the reset.
func ResetGitCall(ctx context.Context, args []string, run func(context.Context) (string, error)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, resetGitTimeout)
	defer cancel()
	out, err := run(ctx)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("git %s did not finish within %s: %w", strings.Join(args, " "), resetGitTimeout, err)
	}
	return out, err
}

// FreshSettings are the .git/config and .git/info/exclude a new checkout
// of a session gets, and the token of the reset that puts them in place:
// a plan an earlier attempt left counts only when it carries that token,
// which the server keeps outside the checkout. Agent is the harness of
// the session's agent.
type FreshSettings struct {
	Config, Exclude []byte
	Token           string
	Agent           string
}

// LFSConfigChanged is the note ResetCarriedGit adds for a work-tree
// .lfsconfig that is new or differs from the base commit's: git-lfs reads
// it as settings.
const LFSConfigChanged = ".lfsconfig in the work tree differs from the base commit."

// VMCheckoutSettings are the git configuration steps the first boot of a
// VM checkout applies to its prepared clone, in order, after
// SetCheckoutOrigin.
func VMCheckoutSettings(id guest.Checkout) [][]string {
	return [][]string{
		{"config", cfgBase, id.Base},
		{"config", cfgBranch, id.Branch},
		{"config", cfgWorkspace, id.Workspace},
	}
}

// freshSettings are the settings a new checkout of key's session gets with
// origin: a clone of the workspace repository, as a checkout's clone makes
// it, given checkoutSettings or, on a VM disk, VMCheckoutSettings.
func (e *Engine) freshSettings(ctx context.Context, key domain.RunID, meta runMeta, origin string) (FreshSettings, error) {
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return FreshSettings{}, err
	}
	tmp, err := os.MkdirTemp(e.cfg.CheckoutsDir, "settings-*"+reopenStaging)
	if err != nil {
		return FreshSettings{}, fmt.Errorf("gitengine: make the git settings of session %s: %w", key, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	dir := filepath.Join(tmp, "checkout")
	if err = e.cloneRepo(ctx, meta.Workspace, dir, "--quiet", "--shared", "--no-checkout", repo, dir); err != nil {
		return FreshSettings{}, err
	}
	steps := checkoutSettings(meta)
	if meta.VM {
		steps = VMCheckoutSettings(guest.Checkout{Base: meta.Base, Branch: cmp.Or(meta.WorkingBranch, meta.Branch), Workspace: string(meta.Workspace)})
	}
	if err = e.applySettings(ctx, dir, steps); err != nil {
		return FreshSettings{}, err
	}
	git := func(args ...string) (string, error) { return e.git(ctx, dir, args...) }
	if err = SetCheckoutOrigin(git, origin, "", ""); err != nil {
		return FreshSettings{}, fmt.Errorf("gitengine: make the git settings of session %s: %w", key, err)
	}
	var fresh FreshSettings
	if fresh.Config, err = os.ReadFile(filepath.Join(dir, ".git", "config")); err != nil {
		return FreshSettings{}, err
	}
	fresh.Exclude, err = os.ReadFile(filepath.Join(dir, ".git", "info", "exclude"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return FreshSettings{}, err
	}
	return fresh, nil
}

// resetKept resets the git directory of key's checkout on the server's
// disk to origin's settings (ResetCarriedGit), once for the confined
// sandbox after, and records the reset until TakeCheckoutReset reads it.
func (e *Engine) resetKept(ctx context.Context, key domain.RunID, checkout, origin, after, agent string) error {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return err
	}
	if meta.ResetAfter == after {
		return RemoveResetPlan(checkout)
	}
	fresh, err := e.freshSettings(ctx, key, meta, origin)
	if err != nil {
		return err
	}
	if fresh.Token, err = e.resetToken(key, &meta, after); err != nil {
		return err
	}
	fresh.Agent = agent
	reset, err := ResetCarriedGit(checkout, meta.Base, fresh, func(inCheckout bool, input []byte, args ...string) (string, error) {
		dir := ""
		if inCheckout {
			dir = checkout
		}
		return ResetGitCall(ctx, args, func(ctx context.Context) (string, error) {
			return e.gitInputRaw(ctx, dir, e.gitEnv(), input, args...)
		})
	})
	if err != nil {
		return fmt.Errorf("gitengine: %s of session %s: %w", domain.ResetFailed, key, err)
	}
	meta.ResetAfter, meta.ResetRemoved, meta.ResetNotes = after, reset.Removed, reset.Notes
	if err = e.writeRunMeta(key, meta); err != nil {
		return err
	}
	return RemoveResetPlan(checkout)
}

// resetToken is the token of key's reset after the confined sandbox
// after, made and kept in its metadata on the first attempt, so a retry
// has the same one.
func (e *Engine) resetToken(key domain.RunID, meta *runMeta, after string) (string, error) {
	if meta.ResetTokenFor == after && meta.ResetToken != "" {
		return meta.ResetToken, nil
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("gitengine: make the reset token of session %s: %w", key, err)
	}
	meta.ResetToken, meta.ResetTokenFor = hex.EncodeToString(random[:]), after
	if err := e.writeRunMeta(key, *meta); err != nil {
		return "", err
	}
	return meta.ResetToken, nil
}

// CheckoutReset records that the boot of key's VM checkout put its reset
// settings in place, and what that reset did.
func (e *Engine) CheckoutReset(key domain.RunID, reset guest.Reset) error {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return err
	}
	meta.ResetSettings, meta.ResetExclude, meta.ResetAgent = "", "", ""
	meta.ResetRemoved, meta.ResetNotes = reset.Removed, reset.Notes
	return e.writeRunMeta(key, meta)
}

// TakeCheckoutReset returns what the last reset of key's checkout did and
// forgets it, so it is noted once.
func (e *Engine) TakeCheckoutReset(key domain.RunID) (guest.Reset, error) {
	meta, err := e.readRunMeta(key)
	if errors.Is(err, ErrRunMetadataNotFound) {
		return guest.Reset{}, nil
	}
	if err != nil || len(meta.ResetRemoved) == 0 && len(meta.ResetNotes) == 0 {
		return guest.Reset{}, err
	}
	reset := guest.Reset{Removed: meta.ResetRemoved, Notes: meta.ResetNotes}
	meta.ResetRemoved, meta.ResetNotes = nil, nil
	return reset, e.writeRunMeta(key, meta)
}

// ResetCarriedGit gives the checkout at dir the git directory a new
// checkout of its session gets, after a confined sandbox wrote to it, and
// leaves no other git directory in its work tree:
//
//   - .git/config and .git/info/exclude become fresh's, each written whole
//     by a rename;
//   - the hooks other than git's samples, and resetGitPaths, the files git
//     follows or resumes from, are removed;
//   - each .git in the work tree is removed when it is a file and set aside
//     when it is a directory, and so is a bare repository and the folder
//     of each gitlink of base's tree, or of the index when that tree
//     cannot be read whole;
//   - the replace refs and the index's assume-unchanged and skip-worktree
//     marks are dropped;
//   - each agent settings file new or changed since base is set aside, and
//     every other path changed since base is named (setAsideAgentSettings).
//
// What it sets aside goes to a new numbered folder under .git; nothing is
// deleted from the work tree. It opens nothing through a symlink and
// trusts no entry it finds where it writes. It first records its plan in
// .git and keeps it until RemoveResetPlan, so a retry after a reset or a
// later step of the start failed names what an earlier attempt removed;
// a plan it finds only adds names. The work tree's
// .lfsconfig is left as it is and noted when new or changed from base's.
// The reset names keys and paths, never a value.
func ResetCarriedGit(dir, base string, fresh FreshSettings, git ResetGit) (guest.Reset, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return guest.Reset{}, err
	}
	defer func() { _ = root.Close() }()
	gitRoot, err := rootfs.OpenRoot(root, ".git")
	if err != nil {
		return guest.Reset{}, err
	}
	defer func() { _ = gitRoot.Close() }()
	info, err := gitRoot.Stat(".")
	if err != nil {
		return guest.Reset{}, err
	}
	r := &resetRun{root: root, git: gitRoot, token: fresh.Token, agent: fresh.Agent}
	r.owner = ownerOf(info)
	r.readPlan()

	changed, err := changedKeys(gitRoot, fresh.Config, git)
	if err != nil {
		return guest.Reset{}, err
	}
	r.remove(changed...)
	state, err := gitStatePaths(gitRoot)
	if err != nil {
		return guest.Reset{}, err
	}
	modules, err := gitRoot.Lstat("modules")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return guest.Reset{}, err
	}
	if err == nil && !modules.IsDir() {
		state = append(state, "modules")
	}
	for _, rel := range state {
		r.remove(".git/" + rel)
	}
	nested, err := nestedGitDirs(root)
	if err != nil {
		return guest.Reset{}, err
	}
	for _, n := range nested {
		if !n.dir {
			r.remove(n.path)
		}
	}
	if err = r.writePlan(); err != nil {
		return guest.Reset{}, err
	}

	for _, rel := range state {
		if err = removeGitPath(gitRoot, rel, r.owner); err != nil {
			return guest.Reset{}, fmt.Errorf("remove .git/%s: %w", rel, err)
		}
	}
	for _, n := range nested {
		if err = r.dropNested(n); err != nil {
			return guest.Reset{}, err
		}
	}
	if modules != nil && modules.IsDir() {
		if err = r.setAside(movedModules, ".git/modules"); err != nil {
			return guest.Reset{}, err
		}
	}
	if err = replaceGitFile(gitRoot, "config", fresh.Config, r.owner); err != nil {
		return guest.Reset{}, err
	}
	if err = removeUnder(gitRoot, "info/exclude"); err != nil {
		return guest.Reset{}, err
	}
	if err = mkdirOwned(gitRoot, "info", r.owner); err != nil {
		return guest.Reset{}, err
	}
	if err = replaceGitFile(gitRoot, "info/exclude", fresh.Exclude, r.owner); err != nil {
		return guest.Reset{}, err
	}

	// git now reads only fresh's settings in the checkout.
	if base == "" {
		return guest.Reset{}, errors.New("compare the work tree with its base commit: no base commit")
	}
	tree, err := readBaseTree(base, git)
	if err != nil {
		tree = nil
	}
	if err = r.setAsideGitlinks(tree, git); err != nil {
		return guest.Reset{}, err
	}
	if err = r.dropIndexMarks(git); err != nil {
		return guest.Reset{}, err
	}
	if err = r.dropReplaceRefs(git); err != nil {
		return guest.Reset{}, err
	}
	if err = r.setAsideAgentSettings(tree); err != nil {
		return guest.Reset{}, err
	}
	if err = r.writeRestoreLines(); err != nil {
		return guest.Reset{}, err
	}
	return r.reset(), nil
}

// RemoveResetPlan removes the record ResetCarriedGit keeps in the checkout
// at dir, once its reset is recorded where the session reads it.
func RemoveResetPlan(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	gitRoot, err := rootfs.OpenRoot(root, ".git")
	if err != nil {
		return fmt.Errorf("remove the record of the reset: %w", err)
	}
	defer func() { _ = gitRoot.Close() }()
	if err = gitRoot.RemoveAll(resetPlanFile); err != nil {
		return fmt.Errorf("remove the record of the reset: %w", err)
	}
	return nil
}

// changedKeys are the keys of the configuration in gitRoot whose values
// differ from fresh's, or ".git/config" alone when git cannot list it.
func changedKeys(gitRoot *os.Root, fresh []byte, git ResetGit) ([]string, error) {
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
// maxResetConfig, or git cannot read. The configuration reaches git on its
// standard input, so no copy of it leaves .git.
func oldValues(gitRoot *os.Root, git ResetGit) (values map[string][]string, listed bool) {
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
// read by git from its standard input with no include followed.
func configValues(text []byte, git ResetGit) (map[string][]string, error) {
	out, err := git(false, text, "config", "--file", "-", "--no-includes", "--null", "--list")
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

// replaceGitFile writes data as rel in gitRoot through a new file, owned
// as gitRoot is, renamed over the old one; an entry already where the new
// file goes is removed first.
func replaceGitFile(gitRoot *os.Root, rel string, data []byte, owner *fileOwner) error {
	next := rel + ".cloudfield-new"
	if err := gitRoot.RemoveAll(next); err != nil {
		return err
	}
	f, err := gitRoot.OpenFile(next, os.O_WRONLY|os.O_CREATE|os.O_EXCL|openNoFollow, 0o644)
	if err != nil {
		return fmt.Errorf("write the new .git/%s: %w", rel, err)
	}
	_, err = f.Write(data)
	if err == nil && owner != nil {
		err = f.Chown(owner.uid, owner.gid)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = gitRoot.Rename(next, rel)
	}
	if err != nil {
		_ = gitRoot.Remove(next)
		return fmt.Errorf("write the new .git/%s: %w", rel, err)
	}
	return nil
}

// mkdirOwned makes the directory rel in gitRoot, owned as gitRoot is, when
// it is not there.
func mkdirOwned(gitRoot *os.Root, rel string, owner *fileOwner) error {
	err := gitRoot.Mkdir(rel, 0o755)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err == nil && owner != nil {
		err = gitRoot.Lchown(rel, owner.uid, owner.gid)
	}
	return err
}
