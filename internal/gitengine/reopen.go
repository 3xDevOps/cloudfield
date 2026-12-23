package gitengine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/carry/credscan"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// ReopenHow is what ReopenRunCheckout did for one checkout.
type ReopenHow string

const (
	// ReopenReused is a checkout still on disk, used as it was.
	ReopenReused ReopenHow = "reused"
	// ReopenAtTip is a new checkout of the session's branch at its tip.
	ReopenAtTip ReopenHow = "tip"
	// ReopenAtReturned is a new checkout of the session's branch at the
	// commit the session ended with, which only another branch holds: the
	// branch in the workspace's repository is behind it and was not moved.
	ReopenAtReturned ReopenHow = "returned"
	// ReopenRecreated is a new checkout of a branch that was gone, made
	// again at the last commit the session published.
	ReopenRecreated ReopenHow = "recreated"
	// ReopenAtForkPoint is a new checkout of a branch that was gone with
	// every commit the session published, made again at its fork point.
	ReopenAtForkPoint ReopenHow = "fork_point"
)

// ReopenedCheckout is what ReopenRunCheckout did for the checkout of Key at
// Path. At is the commit a new checkout starts at, and Published the last
// commit the session published, when its history records one. Restored is
// set once the disk of a new checkout was made from the checkout's saved
// image instead: it then holds what the session left, not At.
type ReopenedCheckout struct {
	Key           domain.RunID
	How           ReopenHow
	Path          string
	At, Published string
	Restored      bool
}

// reopenStaging is the suffix of the folder beside a checkout that a reopen
// clones into, so the checkout's own path only ever holds a whole checkout.
const reopenStaging = ".reopen"

// Reopened is what ReopenRunCheckout did for each repository of a session,
// its main repository first.
type Reopened []ReopenedCheckout

// ReopenRunCheckout gives run, a session made before, a checkout of each of
// its repositories again: the one still on disk as it is, or else a new one
// on the session's branch at its tip, with the fork point the row records.
// A branch that is gone is made again at the last commit the session
// published, or at the fork point once that commit is gone too. A checkout
// in a VM gets its disk when its VM is made, and the first boot puts the
// branch there. origins names each workspace's origin remote, and
// copyObjects is CreateRunCheckoutAt's. carried is true when the session's
// sandbox is or ever was confined; only then does a kept checkout take its
// origin from origins. A resetAfter other than "" is the confined sandbox
// whose writes to the git settings of each kept checkout this start, which
// is not confined, replaces (ResetCarriedGit). A failure leaves nothing it
// made.
func (e *Engine) ReopenRunCheckout(ctx context.Context, run *domain.Run, origins map[domain.WorkspaceID]string, copyObjects, carried bool, resetAfter string) (Reopened, error) {
	repos := append([]domain.RunRepo{{WorkspaceID: run.WorkspaceID, Branch: run.Branch, WorkingBranch: run.WorkingBranch, BaseBranch: run.BaseBranch, BaseCommit: run.BaseCommit, Key: run.ID}}, run.Extras...)
	out := make(Reopened, len(repos))
	errs := make([]error, len(repos))
	var wg sync.WaitGroup
	for i, r := range repos {
		// The row records the last commit of the main repository alone.
		last := ""
		if i == 0 {
			last = run.LastCommit
		}
		wg.Go(func() {
			out[i], errs[i] = e.reopenCheckout(ctx, r, last, origins[r.WorkspaceID], copyObjects, carried, resetAfter, run.Harness)
			if errs[i] != nil && i > 0 {
				errs[i] = fmt.Errorf("repo %q (workspace %s): %w", r.Name, r.WorkspaceID, errs[i])
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, errors.Join(err, e.DropReopenedCheckout(context.WithoutCancel(ctx), out))
	}
	return out, nil
}

func (e *Engine) reopenCheckout(ctx context.Context, r domain.RunRepo, last, origin string, copyObjects, carried bool, resetAfter, agent string) (ReopenedCheckout, error) {
	checkout, err := e.checkoutPath(r.Key)
	if err != nil {
		return ReopenedCheckout{}, err
	}
	kept, err := e.keptCheckout(r.Key, checkout)
	if err != nil {
		return ReopenedCheckout{}, err
	}
	if kept {
		if err = e.reoriginKept(ctx, r.Key, checkout, origin, carried, resetAfter, agent); err != nil {
			return ReopenedCheckout{}, err
		}
		return ReopenedCheckout{Key: r.Key, How: ReopenReused, Path: checkout}, nil
	}
	if err = e.checkBranchName(ctx, r.Branch); err != nil {
		return ReopenedCheckout{}, err
	}
	repo, err := e.existingRepoPath(r.WorkspaceID)
	if err != nil {
		return ReopenedCheckout{}, err
	}
	store, err := e.snapshotStorePath(r.Key)
	if err != nil {
		return ReopenedCheckout{}, err
	}
	published := cmp.Or(readRefBestEffort(ctx, e, store, publishedTipRef), last)
	returned, err := e.returnedCommit(r.Key)
	if err != nil {
		return ReopenedCheckout{}, err
	}
	if returned != "" && (published == "" || e.isAncestor(ctx, repo, published, returned)) {
		published = returned
	}
	at, how, err := e.reopenBranch(ctx, repo, r, published, last)
	if err != nil {
		return ReopenedCheckout{}, err
	}
	if how == ReopenAtTip && returned != "" && at != returned && e.isAncestor(ctx, repo, at, returned) {
		at, how = returned, ReopenAtReturned
	}
	meta := runMeta{Base: r.BaseCommit, Branch: r.Branch, WorkingBranch: r.WorkingBranch, BaseBranch: r.BaseBranch, Workspace: r.WorkspaceID}
	if e.cfg.VM != nil {
		// The disk is cut over the base branch's prepared disk, which the
		// server keeps, unless the base is another session's branch.
		meta.VM, meta.Origin, meta.Confined, meta.RecordsWatch, meta.Head, meta.Cut = true, origin, domain.CarriedOrigin(origin), true, at, r.BaseCommit
		if !e.isSessionBranch(ctx, repo, r.BaseBranch) {
			meta.Cut = cmp.Or(readRefBestEffort(ctx, e, repo, "refs/heads/"+r.BaseBranch), r.BaseCommit)
		}
		if err = e.writeRunMeta(r.Key, meta); err == nil {
			if err = os.Mkdir(checkout, 0o700); errors.Is(err, fs.ErrExist) {
				err = nil
			}
		}
	} else {
		staging := checkout + reopenStaging
		if err = e.cloneCheckout(ctx, r.WorkspaceID, repo, staging, copyObjects); err == nil {
			err = e.checkOutAt(ctx, r.Key, staging, at, origin, meta)
		}
		if err == nil {
			err = e.restoreCarry(ctx, r.Key, repo, staging)
		}
		if err == nil {
			err = os.Rename(staging, checkout)
		}
		if err == nil {
			err = e.attachHistory(ctx, r.Key)
		}
		if err != nil {
			_ = os.RemoveAll(staging)
		}
	}
	if err != nil {
		_ = os.RemoveAll(checkout)
		if how != ReopenAtTip && how != ReopenAtReturned {
			_ = e.updateRefs(context.WithoutCancel(ctx), repo, "", deleteRefLines("refs/heads/"+r.Branch, at)...)
		}
		return ReopenedCheckout{}, fmt.Errorf("gitengine: reopen the checkout of session %s: %w", r.Key, err)
	}
	return ReopenedCheckout{Key: r.Key, How: how, Path: checkout, At: at, Published: published}, nil
}

// attachHistory points the diff history of key back at its checkout reader
// when it borrows its workspace repository's objects since its checkout
// went: such a history reads no checkout, so the session would hold none of
// what its new checkout was given or writes. The new checkout, cloned from
// that repository, holds every object the history borrowed, so its pins
// there go, and the next operation on the history fills the reader. A
// failure leaves the history borrowing as it was.
func (e *Engine) attachHistory(ctx context.Context, key domain.RunID) error {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	locks := e.storeLocksOf(key)
	if err = locks.alternates.LockContext(ctx); err != nil {
		return fmt.Errorf("gitengine: wait for the checkout reader of session %s: %w", key, err)
	}
	defer locks.alternates.Unlock()
	lender, err := e.borrowedRepo(store)
	if err != nil || lender == "" {
		return err
	}
	previous, err := os.ReadFile(filepath.Join(store, "objects", "info", "alternates"))
	if err != nil {
		return err
	}
	reader := filepath.Join(store, checkoutReaderDir, "objects")
	if err = os.MkdirAll(reader, 0o700); err == nil {
		_, err = borrowObjects(store, reader, key)
	}
	if err == nil {
		var release func()
		if release, err = e.fenceRepo(ctx, lender); err == nil {
			err = e.unpinHistory(ctx, key, lender)
			release()
		}
	}
	if err != nil {
		_, restoreErr := borrowObjects(store, strings.TrimSpace(string(previous)), key)
		return errors.Join(fmt.Errorf("gitengine: point the history of session %s at its new checkout: %w", key, err), restoreErr)
	}
	return nil
}

// removeReopenStaging removes what a server stopped during a reopen left in
// the folders it clones into. It runs at start, before any reopen.
func (e *Engine) removeReopenStaging() {
	staged, _ := filesIn(e.cfg.CheckoutsDir, func(name string) bool { return strings.HasSuffix(name, reopenStaging) })
	for _, dir := range staged {
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("gitengine: cannot remove an unfinished reopen", "path", dir, "error", err)
		}
	}
}

// KeptRunCheckout is a session's checkout still on disk: its directory, and
// for one on a VM disk whether its VM last started confined.
type KeptRunCheckout struct {
	Kept     bool
	Path     string
	VM       bool
	Confined bool
}

// KeptCheckoutOf reports key's checkout as a reopen would keep it.
func (e *Engine) KeptCheckoutOf(key domain.RunID) (KeptRunCheckout, error) {
	checkout, err := e.checkoutPath(key)
	if err != nil {
		return KeptRunCheckout{}, err
	}
	kept, err := e.keptCheckout(key, checkout)
	if err != nil || !kept {
		return KeptRunCheckout{}, err
	}
	out := KeptRunCheckout{Kept: true, Path: checkout}
	if meta, err := e.readRunMeta(key); err == nil && meta.VM {
		out.VM, out.Confined = true, meta.Confined
	}
	return out, nil
}

// ReoriginRunCheckout gives each of run's checkouts still on disk the
// origin origins names for its workspace, as a reopen gives a checkout it
// keeps; carried and resetAfter are ReopenRunCheckout's.
func (e *Engine) ReoriginRunCheckout(ctx context.Context, run *domain.Run, origins map[domain.WorkspaceID]string, carried bool, resetAfter string) error {
	repos := append([]domain.RunRepo{{WorkspaceID: run.WorkspaceID, Key: run.ID}}, run.Extras...)
	for _, r := range repos {
		checkout, err := e.checkoutPath(r.Key)
		if err != nil {
			return err
		}
		kept, err := e.keptCheckout(r.Key, checkout)
		if err != nil {
			return err
		}
		if kept {
			if err = e.reoriginKept(ctx, r.Key, checkout, origins[r.WorkspaceID], carried, resetAfter, run.Harness); err != nil {
				return err
			}
		}
	}
	return nil
}

// reoriginKept gives a checkout a reopen keeps the origin it is given when
// that origin or the checkout's own is the carried endpoint, adding it to a
// checkout with none, and no origin when it is given none; any other kept
// checkout keeps its origin. Of a
// session not carried, only a checkout whose origin is the endpoint is
// changed, and one whose git configuration names no endpoint runs no git.
// A host checkout given the endpoint also loses its redirects
// (DropRedirects), and one given resetAfter its git settings (resetKept).
// A VM checkout's origin is its metadata's, which its VM applies at the
// next boot, beside whether that boot is confined and the settings a
// reset puts in place, which take origin as a new checkout does.
func (e *Engine) reoriginKept(ctx context.Context, key domain.RunID, checkout, origin string, carried bool, resetAfter, agent string) error {
	given := origin
	if origin == NoCheckoutOrigin {
		origin = ""
	}
	if meta, err := e.readRunMeta(key); err == nil && meta.VM {
		reset := resetAfter != "" && meta.ResetAfter != resetAfter
		if !carried && !domain.CarriedOrigin(meta.Origin) && !reset {
			return nil
		}
		confined := domain.CarriedOrigin(origin)
		if !confined && !domain.CarriedOrigin(meta.Origin) {
			origin = meta.Origin
		}
		if meta.Origin == origin && meta.Confined == confined && !reset {
			return nil
		}
		meta.Origin, meta.Confined = origin, confined
		if reset {
			if err = e.planVMReset(ctx, key, &meta, given, resetAfter, agent); err != nil {
				return err
			}
		}
		return e.writeRunMeta(key, meta)
	}
	if resetAfter != "" {
		if err := e.resetKept(ctx, key, checkout, given, resetAfter, agent); err != nil {
			return err
		}
	}
	if domain.CarriedOrigin(origin) {
		if err := DropRedirects(checkout, func(args ...string) (string, error) { return e.git(ctx, checkout, args...) }); err != nil {
			return fmt.Errorf("gitengine: reset the redirects of session %s: %w", key, err)
		}
	}
	if !carried {
		config, err := os.ReadFile(filepath.Join(checkout, ".git", "config"))
		if err == nil && !strings.Contains(string(config), "http://"+domain.CarriedGitHost+"/") {
			return nil
		}
	}
	current, err := e.git(ctx, checkout, "remote", "get-url", "origin")
	if err != nil {
		remotes, listErr := e.git(ctx, checkout, "remote")
		if listErr != nil {
			return fmt.Errorf("gitengine: list the remotes of session %s: %w", key, listErr)
		}
		if slices.Contains(strings.Fields(remotes), "origin") {
			return fmt.Errorf("gitengine: read the origin of session %s: %w", key, err)
		}
		current = ""
	}
	if current == origin || !domain.CarriedOrigin(origin) && !domain.CarriedOrigin(current) {
		return nil
	}
	if origin == "" {
		if _, err = e.git(ctx, checkout, "remote", "remove", "origin"); err != nil {
			return fmt.Errorf("gitengine: remove the origin of session %s: %w", key, err)
		}
		return nil
	}
	verb := "set-url"
	if current == "" {
		verb = "add"
	}
	if _, err = e.git(ctx, checkout, "remote", verb, "origin", origin); err != nil {
		return fmt.Errorf("gitengine: point session %s at its origin: %s", key, strings.ReplaceAll(err.Error(), origin, "<origin>"))
	}
	return nil
}

// planVMReset records in meta, and in the metadata of key's VM checkout,
// the git settings its next boot puts in place of those the confined
// sandbox resetAfter could write, with origin as a new checkout takes it.
func (e *Engine) planVMReset(ctx context.Context, key domain.RunID, meta *runMeta, origin, resetAfter, agent string) error {
	fresh, err := e.freshSettings(ctx, key, *meta, origin)
	if err != nil {
		return err
	}
	meta.ResetAfter, meta.ResetSettings, meta.ResetExclude, meta.ResetAgent = resetAfter, string(fresh.Config), string(fresh.Exclude), agent
	_, err = e.resetToken(key, meta, resetAfter)
	return err
}

// DropRedirects unsets each credscan.RedirectKeys key in every git
// configuration file of the checkout at dir that credscan.CheckoutConfig
// finds one in, running git in the checkout through git. A carried start
// runs it, so a redirect a carried sandbox wrote is gone at the next one.
func DropRedirects(dir string, git func(args ...string) (string, error)) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	_, redirected, err := credscan.CheckoutConfig(root)
	_ = root.Close()
	if err != nil {
		return fmt.Errorf("read the checkout's git configuration: %w", err)
	}
	for _, file := range redirected {
		out, listErr := git("config", "--file", file, "--name-only", "--get-regexp", credscan.RedirectKeys)
		if exitErr, ok := errors.AsType[*exec.ExitError](listErr); ok && exitErr.ExitCode() == 1 {
			continue
		}
		if listErr != nil {
			return fmt.Errorf("list the redirects in %s: %w", file, listErr)
		}
		keys := strings.Split(strings.TrimSpace(out), "\n")
		slices.Sort(keys)
		for _, key := range slices.Compact(keys) {
			if _, err = git("config", "--file", file, "--unset-all", key); err != nil {
				return fmt.Errorf("unset %s in %s: %w", key, file, err)
			}
		}
	}
	return nil
}

// keptCheckout reports whether key's checkout is still there: its
// directory, and for a checkout in a VM its disk too.
func (e *Engine) keptCheckout(key domain.RunID, checkout string) (bool, error) {
	if _, err := os.Stat(checkout); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("gitengine: checkout of session %s: %w", key, err)
	}
	if meta, err := e.readRunMeta(key); err != nil || !meta.VM {
		return true, nil
	}
	_, err := os.Stat(filepath.Join(checkout, vmCheckoutDisk))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("gitengine: checkout disk of session %s: %w", key, err)
	}
	return true, nil
}

// reopenBranch returns the commit r's branch is at in repo, making the
// branch again when it is gone: at published or last, whichever repo still
// holds, or else at the fork point.
func (e *Engine) reopenBranch(ctx context.Context, repo string, r domain.RunRepo, published, last string) (string, ReopenHow, error) {
	ref := "refs/heads/" + r.Branch
	if tip := readRefBestEffort(ctx, e, repo, ref); tip != "" {
		return tip, ReopenAtTip, nil
	}
	at, how := r.BaseCommit, ReopenAtForkPoint
	for _, c := range []string{published, last} {
		if validObjectID(c) && e.objectType(ctx, repo, c) == "commit" {
			at, how = c, ReopenRecreated
			break
		}
	}
	claimed, err := e.claimBranch(ctx, repo, r.Branch, at)
	if err != nil {
		return "", "", fmt.Errorf("gitengine: make branch %s of session %s again at %s: %w", r.Branch, r.Key, at, err)
	}
	if claimed {
		return at, how, nil
	}
	// A push made the branch meanwhile.
	if tip := readRefBestEffort(ctx, e, repo, ref); tip != "" {
		return tip, ReopenAtTip, nil
	}
	return "", "", fmt.Errorf("gitengine: branch %s of session %s came and went while it was made again", r.Branch, r.Key)
}

// DropReopenedCheckout removes what ReopenRunCheckout, or a launch's
// checkouts given as ReopenRecreated at their base, made, for a start
// that failed before its session's agent ran there: each checkout it made
// new, with its disk and identity, and each branch it made again while
// that is still where it was made. A checkout it reused stays as it is,
// and so does one whose disk was restored from its saved image, with a
// branch made again for it: the next start reuses that disk, restoring
// nothing and making no branch.
func (e *Engine) DropReopenedCheckout(ctx context.Context, reopened Reopened) error {
	var errs []error
	for _, c := range reopened {
		if c.How == "" || c.How == ReopenReused || c.Restored {
			continue
		}
		meta, err := e.readRunMeta(c.Key)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err = e.removeRunCheckout(ctx, c.Key, false); err != nil {
			errs = append(errs, err)
			continue
		}
		if c.How == ReopenAtTip || c.How == ReopenAtReturned {
			continue
		}
		repo, err := e.existingRepoPath(meta.Workspace)
		if err == nil && readRefBestEffort(ctx, e, repo, "refs/heads/"+meta.Branch) == c.At {
			err = e.updateRefs(ctx, repo, "", deleteRefLines("refs/heads/"+meta.Branch, c.At)...)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("gitengine: delete branch %s of session %s made again at %s: %w", meta.Branch, c.Key, c.At, err))
		}
	}
	return errors.Join(errs...)
}

// InstallVMCheckoutHead gives the checkout of key, on a disk cut for a
// reopen, the objects of the commit its first boot puts the branch at that
// the disk was cut without, before that boot sets the checkout up. It does
// nothing for any other checkout.
func (e *Engine) InstallVMCheckoutHead(ctx context.Context, key domain.RunID, g *guest.Git) error {
	meta, err := e.readRunMeta(key)
	if errors.Is(err, ErrRunMetadataNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !meta.VM || meta.Head == "" || meta.Head == meta.Cut {
		return nil
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return err
	}
	pack, writer := io.Pipe()
	packed := make(chan struct{})
	go func() {
		defer close(packed)
		_ = writer.CloseWithError(e.packObjects(ctx, repo, []string{meta.Head}, []string{cmp.Or(meta.Cut, meta.Base)}, writer))
	}()
	err = g.Install(ctx, string(key), nil, "", "", pack)
	_ = pack.CloseWithError(io.ErrClosedPipe)
	<-packed
	if err != nil {
		return fmt.Errorf("gitengine: bring commit %s of session %s to its new disk: %w", meta.Head, key, vmErr(err))
	}
	return nil
}

// forgetReopen forgets where the first boot of key's checkout on a disk
// cut for a reopen puts its branch: the session started there.
func (e *Engine) forgetReopen(key domain.RunID) error {
	if meta, err := e.readRunMeta(key); err != nil || meta.Head == "" {
		return nil
	}
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	meta, err := e.readRunMeta(key)
	if err != nil {
		return err
	}
	meta.Head, meta.Cut = "", ""
	return e.writeRunMeta(key, meta)
}
