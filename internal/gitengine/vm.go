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
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// VM is where checkouts that live on their session VM's disks come from.
type VM struct {
	Disks VMDisks
	// RunDiskBytes is the server's per-session limit, zero for the default.
	RunDiskBytes int64
	// Guest returns the git service of the VM named vm, the session's run
	// ID; it fails with guest.ErrVMNotRunning when the VM is known not to
	// run.
	Guest func(ctx context.Context, vm domain.RunID) (*guest.Git, error)
}

// VMDisks is the part of the VM image store checkout disks come from.
type VMDisks interface {
	// With no fill, a missing disk returns an empty ID without building it.
	NewCheckoutDisk(ctx context.Context, key string, size int64, need func(ctx context.Context) (uint64, error), fill func(ctx context.Context, dir string) error, path string) (string, error)
	KeepCheckoutDisk(ctx context.Context, group, slot, key string, size int64, need func(ctx context.Context) (uint64, error), fill func(ctx context.Context, dir string) error) error
	KeptCheckoutDisks(group string) ([]string, error)
	ForgetCheckoutDisks(group string) error
}

const (
	// vmCheckoutDiskBytes is the size of every checkout filesystem. The
	// disks are sparse, so only what a session writes takes space.
	vmCheckoutDiskBytes = 128 << 30
	vmCheckoutDisk      = "disk.qcow2"
	// PreparedBranch is the branch a prepared checkout disk is on. The VM
	// renames it to the run branch on the checkout's first boot.
	PreparedBranch = "cloudfield-prepared"
	// PreparedDir is the checkout's directory on a prepared disk, which
	// keeps the filesystem's lost+found out of it.
	PreparedDir = "checkout"
)

// createVMCheckout claims the run branch and records the checkout; its
// disk is made when the VM is created, which knows the user who owns it.
func (e *Engine) createVMCheckout(ctx context.Context, repo string, ws domain.WorkspaceID, run domain.RunID, checkoutPath, baseCommit, baseBranch, prefix, task, named, working, origin string, spare bool) (string, string, error) {
	branch, ref, err := e.reserveRunRef(ctx, repo, baseCommit, baseBranch, prefix, run, task, named, spare)
	if err != nil {
		return "", "", err
	}
	release := func() {
		_ = os.RemoveAll(checkoutPath)
		if delErr := e.updateRefs(ctx, repo, "", deleteRefLines(ref, baseCommit)...); delErr != nil {
			slog.Warn("gitengine: release reserved run branch", "run", run, "branch", branch, "error", delErr)
		}
	}
	if err := os.Mkdir(checkoutPath, 0o700); err != nil {
		release()
		return "", "", fmt.Errorf("gitengine: create checkout for session %s: %w", run, err)
	}
	meta := runMeta{Base: baseCommit, Branch: branch, WorkingBranch: working, BaseBranch: baseBranch, Workspace: ws, VM: true, Origin: origin, Confined: domain.CarriedOrigin(origin), Spare: spare, RecordsWatch: true}
	if working != "" {
		// First boot resets the branch instead of renaming over an existing default branch.
		meta.Head = baseCommit
	}
	if err := e.writeRunMeta(run, meta); err != nil {
		release()
		return "", "", err
	}
	return checkoutPath, branch, nil
}

// IsVMCheckout reports whether run's checkout lives on a VM disk.
func (e *Engine) IsVMCheckout(run domain.RunID) bool {
	meta, err := e.readRunMeta(run)
	return err == nil && meta.VM
}

// HostCheckout reports that run's checkout is a directory on the server,
// which outlives the session's sandbox. It is false when that cannot be
// read, so a caller never takes a VM's only copy for one the server holds.
func (e *Engine) HostCheckout(run domain.RunID) bool {
	meta, err := e.readRunMeta(run)
	if err != nil || meta.VM {
		return false
	}
	_, err = e.existingCheckoutPath(run)
	return err == nil
}

// VMCheckoutDisk returns the qcow2 disk of the checkout at path, a checkout
// path CreateRunCheckoutAt or ReopenRunCheckout returned, which the VM
// mounts at target, making it on first use: a copy-on-write disk over the
// prepared disk of the checkout's workspace and base, or of the commit a
// reopen cuts it from, whose files belong to uid:gid. ok is false for a
// checkout on the server's disk.
func (e *Engine) VMCheckoutDisk(ctx context.Context, path, target string, uid, gid int) (string, guest.Checkout, bool, error) {
	key, err := e.checkoutRunID(filepath.Clean(path))
	if err != nil {
		return "", guest.Checkout{}, false, nil
	}
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	meta, err := e.readRunMeta(key)
	if errors.Is(err, ErrRunMetadataNotFound) {
		return "", guest.Checkout{}, false, nil
	}
	if err != nil {
		return "", guest.Checkout{}, false, err
	}
	if !meta.VM {
		return "", guest.Checkout{}, false, nil
	}
	if e.cfg.VM == nil {
		return "", guest.Checkout{}, false, fmt.Errorf("gitengine: session %s has its checkout in a VM, and this server runs no VMs", key)
	}
	if meta.Target != target {
		meta.Target = target
		if err = e.writeRunMeta(key, meta); err != nil {
			return "", guest.Checkout{}, false, err
		}
	}
	disk := filepath.Join(path, vmCheckoutDisk)
	if _, statErr := os.Stat(disk); statErr == nil {
		return disk, vmCheckout(key, meta, uid, gid), true, nil
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return "", guest.Checkout{}, false, fmt.Errorf("gitengine: checkout disk of session %s: %w", key, statErr)
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return "", guest.Checkout{}, false, err
	}
	// A previous attempt recorded a plan but never published its overlay.
	// Choose again rather than building a disk for the old commit.
	if meta.Advance {
		meta.Head, meta.Cut, meta.Advance = "", "", false
		if err = e.writeRunMeta(key, meta); err != nil {
			return "", guest.Checkout{}, false, err
		}
	}
	cut := cmp.Or(meta.Cut, meta.Base)
	prepared, need, fill := e.preparedCheckout(meta.Workspace, repo, cut, uid, gid)
	meta.DiskBase, err = e.checkoutDuringRefresh(ctx, key, &meta, uid, gid, repo, prepared, disk)
	if err == nil && meta.DiskBase == "" {
		meta.DiskBase, err = e.cfg.VM.Disks.NewCheckoutDisk(ctx, prepared, vmCheckoutDiskBytes, need, fill, disk)
	}
	if err != nil {
		return "", guest.Checkout{}, false, fmt.Errorf("gitengine: checkout disk of session %s: %w", key, err)
	}
	if err = e.writeRunMeta(key, meta); err != nil {
		return "", guest.Checkout{}, false, err
	}
	// Only the base branch's own commit is kept: a session from an older
	// commit or from its parent session's branch must not take the place of
	// the disk the next launch needs.
	if !meta.Advance && meta.BaseBranch != "" && !e.isSessionBranch(ctx, repo, meta.BaseBranch) && readRefBestEffort(ctx, e, repo, "refs/heads/"+meta.BaseBranch) == cut {
		if err = e.cfg.VM.Disks.KeepCheckoutDisk(ctx, string(meta.Workspace), preparedSlot(uid, gid), prepared, vmCheckoutDiskBytes, need, fill); err != nil {
			return "", guest.Checkout{}, false, fmt.Errorf("gitengine: keep the prepared checkout disk of session %s: %w", key, err)
		}
	}
	return disk, vmCheckout(key, meta, uid, gid), true, nil
}

// During a fast-forward, prefer the exact disk, then a private overlay
// over its predecessor. Never start a build of the older commit.
func (e *Engine) checkoutDuringRefresh(ctx context.Context, key domain.RunID, meta *runMeta, uid, gid int, repo, prepared, disk string) (string, error) {
	e.mu.Lock()
	pending := e.prepareNext[meta.Workspace]
	e.mu.Unlock()
	if meta.Head != "" || pending.from == "" || pending.base != meta.Base || pending.branch != meta.BaseBranch {
		return "", nil
	}
	disks := e.cfg.VM.Disks
	if id, err := disks.NewCheckoutDisk(ctx, prepared, vmCheckoutDiskBytes, nil, nil, disk); err != nil || id != "" {
		return id, err
	}
	// A crash after the overlay becomes visible must not leave a boot
	// that will just rename the old branch without installing the new tip.
	for _, from := range []string{pending.from, pending.earlier} {
		if from == "" || !e.smallCheckoutAdvance(ctx, repo, from, meta.Base) {
			break
		}
		previous := preparedKey(meta.Workspace, from, uid, gid)
		meta.Head, meta.Cut, meta.Advance = meta.Base, from, true
		if err := e.writeRunMeta(key, *meta); err != nil {
			return "", err
		}
		if id, err := disks.NewCheckoutDisk(ctx, previous, vmCheckoutDiskBytes, nil, nil, disk); err != nil || id != "" {
			return id, err
		}
	}
	if !meta.Advance {
		return "", nil
	}
	meta.Head, meta.Cut, meta.Advance = "", "", false
	return "", e.writeRunMeta(key, *meta)
}

// The pack and checkout writes count against the session, unlike the
// shared disk. Only take small steps within the launch's 1 GiB booking.
// A changed attributes file can rewrite even the unchanged files.
func (e *Engine) smallCheckoutAdvance(ctx context.Context, repo, from, to string) bool {
	if limit := e.cfg.VM.RunDiskBytes; limit > 0 && limit < 1<<30 {
		return false
	}
	const listing = 64 << 10
	diff, over, err := e.gitBareBounded(ctx, repo, listing, "diff-tree", "-r", "-z", "--no-renames", "--no-abbrev", from, to, "--")
	if err != nil || over {
		return false
	}
	objects, over, err := e.gitBareBounded(ctx, repo, listing, "rev-list", "--objects", "--no-object-names", to, "^"+from, "--")
	if err != nil || over {
		return false
	}
	// Count new objects once in the pack, then every changed file even
	// where many paths share a blob or the clone already has that blob.
	var ids strings.Builder
	ids.WriteString(objects)
	for diff != "" {
		var header, name string
		header, diff, _ = strings.Cut(diff, "\x00")
		name, diff, _ = strings.Cut(diff, "\x00")
		fields := strings.Fields(header)
		if len(fields) != 5 || name == "" || filepath.Base(name) == ".gitattributes" {
			return false
		}
		if fields[1] != modeNone {
			ids.WriteString(fields[3])
			ids.WriteByte('\n')
		}
	}
	sizes, err := e.gitInput(ctx, repo, e.gitEnv(), []byte(ids.String()), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return false
	}
	remaining := uint64(16 << 20)
	for size := range strings.FieldsSeq(sizes) {
		n, parseErr := strconv.ParseUint(size, 10, 64)
		if parseErr != nil || n > remaining {
			return false
		}
		remaining -= n
	}
	return true
}

// VMCheckout is who the checkout of key on a disk of its VM is now, its
// files owned by uid:gid, for the VM to record at a boot: a claim moves a
// spare session's base and branch. ok is false for a checkout that is gone
// or on the server's disk.
func (e *Engine) VMCheckout(key domain.RunID, uid, gid int) (guest.Checkout, bool, error) {
	meta, err := e.readRunMeta(key)
	if errors.Is(err, ErrRunMetadataNotFound) {
		return guest.Checkout{}, false, nil
	}
	if err != nil || !meta.VM {
		return guest.Checkout{}, false, err
	}
	return vmCheckout(key, meta, uid, gid), true, nil
}

func vmCheckout(key domain.RunID, meta runMeta, uid, gid int) guest.Checkout {
	return guest.Checkout{
		Key: string(key), Workspace: string(meta.Workspace), Branch: cmp.Or(meta.WorkingBranch, meta.Branch),
		Base: meta.Base, BaseBranch: meta.BaseBranch, Origin: meta.Origin, UID: uid, GID: gid, Spare: meta.Spare, Head: meta.Head, Advance: meta.Advance,
		Settings: meta.ResetSettings, Exclude: meta.ResetExclude, ResetToken: meta.ResetToken, ResetAgent: meta.ResetAgent,
	}
}

func preparedSlot(uid, gid int) string { return strconv.Itoa(uid) + "-" + strconv.Itoa(gid) }

func preparedKey(ws domain.WorkspaceID, base string, uid, gid int) string {
	return "checkout-" + string(ws) + "-" + base + "-" + preparedSlot(uid, gid)
}

// preparedCheckout is the key of the prepared disk of base for uid:gid,
// about how many bytes its checkout takes, and what writes that checkout.
func (e *Engine) preparedCheckout(ws domain.WorkspaceID, repo, base string, uid, gid int) (key string, need func(context.Context) (uint64, error), fill func(context.Context, string) error) {
	key = preparedKey(ws, base, uid, gid)
	need = func(ctx context.Context) (uint64, error) { return e.preparedCheckoutBytes(ctx, repo, base) }
	fill = func(ctx context.Context, dir string) error {
		return e.fillPreparedCheckout(ctx, ws, repo, base, filepath.Join(dir, PreparedDir), uid, gid)
	}
	return key, need, fill
}

var errCheckoutTooLarge = errors.New("gitengine: the files of the base commit do not fit a checkout disk")

// preparedCheckoutBytes is about what fillPreparedCheckout writes: a copy of
// repo's objects, and the files of base.
func (e *Engine) preparedCheckoutBytes(ctx context.Context, repo, base string) (uint64, error) {
	out, _, err := e.gitBareBounded(ctx, repo, -1, "count-objects", "-v")
	if err != nil {
		return 0, err
	}
	var objects uint64
	for line := range strings.SplitSeq(out, "\n") {
		for _, field := range []string{"size: ", "size-pack: "} {
			if kib, ok := strings.CutPrefix(line, field); ok {
				n, parseErr := strconv.ParseUint(kib, 10, 64)
				if parseErr != nil {
					return 0, fmt.Errorf("gitengine: size of the objects of %s: %w", repo, parseErr)
				}
				objects += n << 10
			}
		}
	}
	files, err := e.treeBytes(ctx, repo, base, vmCheckoutDiskBytes, errCheckoutTooLarge)
	return objects + files, err
}

// Only a fast-forward can use the old disk: an adoption may replace history.
type checkoutPreparation struct {
	base, branch, from string
	// If another push arrives during a build, some owners can already
	// have the intermediate disk while others still have the earlier one.
	earlier string
}

// prepareCheckouts builds, in the background, the prepared checkout disk of
// the base branch's new commit for every owner a session of ws started as,
// so the next launch does not build it. A workspace builds for one commit at
// a time and skips a commit the base has left by the time its turn comes.
func (e *Engine) prepareCheckouts(ws domain.WorkspaceID, repo string, request checkoutPreparation) {
	if e.cfg.VM == nil {
		return
	}
	e.mu.Lock()
	prior, building := e.prepareNext[ws]
	if building && prior.from != "" && prior.branch == request.branch && prior.base == request.from {
		request.earlier = cmp.Or(prior.earlier, prior.from)
	}
	e.prepareNext[ws] = request
	e.mu.Unlock()
	if building {
		return
	}
	e.preparing.Go(func() {
		for {
			e.prepareSlots(ws, repo, request.base)
			e.mu.Lock()
			next := e.prepareNext[ws]
			if next.base == request.base {
				delete(e.prepareNext, ws)
				e.mu.Unlock()
				return
			}
			e.mu.Unlock()
			request = next
		}
	})
}

func (e *Engine) prepareSlots(ws domain.WorkspaceID, repo, base string) {
	slots, err := e.cfg.VM.Disks.KeptCheckoutDisks(string(ws))
	if err != nil {
		slog.Warn("gitengine: list kept checkout disks", "workspace", ws, "error", err)
		return
	}
	for _, slot := range slots {
		e.mu.Lock()
		superseded := e.prepareNext[ws].base != base
		e.mu.Unlock()
		if superseded || e.pruneCtx.Err() != nil {
			return
		}
		var uid, gid int
		if _, scanErr := fmt.Sscanf(slot, "%d-%d", &uid, &gid); scanErr != nil {
			slog.Warn("gitengine: kept checkout disk has no owner", "workspace", ws, "slot", slot, "error", scanErr)
			continue
		}
		key, need, fill := e.preparedCheckout(ws, repo, base, uid, gid)
		if keepErr := e.cfg.VM.Disks.KeepCheckoutDisk(e.pruneCtx, string(ws), slot, key, vmCheckoutDiskBytes, need, fill); keepErr != nil {
			slog.Warn("gitengine: prepare checkout disk", "workspace", ws, "base", base, "error", keepErr)
		}
	}
}

// fillPreparedCheckout makes the checkout a prepared disk holds: a
// self-contained clone at base on PreparedBranch, owned by uid:gid. The
// clone copies the objects, so the ownership change never reaches the
// workspace repository.
func (e *Engine) fillPreparedCheckout(ctx context.Context, ws domain.WorkspaceID, repo, base, dir string, uid, gid int) error {
	if err := e.cloneRepo(ctx, ws, dir, "--quiet", "--no-hardlinks", "--no-checkout", repo, dir); err != nil {
		return err
	}
	if _, err := e.git(ctx, dir, "checkout", "--quiet", "-b", PreparedBranch, base); err != nil {
		return err
	}
	return ChownCheckout(dir, uid, gid)
}

// ChownCheckout gives every file of the checkout at dir to uid:gid. It is
// for a checkout on a disk of its own, which shares no file with the
// workspace repository.
func ChownCheckout(dir string, uid, gid int) error {
	return filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, uid, gid)
	})
}

// publishVM publishes the run branch at the HEAD of the checkout in the VM.
func (e *Engine) publishVM(ctx context.Context, run domain.RunID, meta runMeta) (string, error) {
	g, err := e.vmGit(ctx, run)
	if errors.Is(err, guest.ErrVMNotRunning) {
		head, stagedErr := e.publishStaged(ctx, run, meta)
		if stagedErr != nil {
			return "", stagedErr
		}
		if head != "" {
			return head, nil
		}
	}
	if err != nil {
		return "", err
	}
	head, err := g.Head(ctx, string(run))
	if err != nil {
		return "", vmErr(err)
	}
	return e.publishVMHead(ctx, run, run, meta, head)
}

// PublishHelperBranch publishes head as the branch of run, a subsession
// that runs beside session host and has no checkout of its own. The commit
// comes from host's checkout, where the park of run's tree left it, and the
// branch moves as PublishRunBranch moves a session's.
func (e *Engine) PublishHelperBranch(ctx context.Context, run, host domain.RunID, head string) (string, error) {
	meta, err := e.readRunMeta(run)
	if err != nil {
		return "", err
	}
	// An end's context has no deadline, and the receive's own limit starts
	// later: a git service that does not answer holds this for one step.
	step, cancel := context.WithTimeout(ctx, e.vmRecordStep)
	defer cancel()
	g, err := e.vmGit(step, host)
	if err != nil {
		return "", err
	}
	// The guest packs from its checked copy of the checkout's objects. A park
	// moves a ref that is not HEAD, so no snapshot brought the copy up to
	// date: this call does. A guest from before the call does it on a read
	// of HEAD, which needs a HEAD that names a commit.
	if err = g.RefreshObjects(step, string(host)); errors.Is(err, guest.ErrGuestRefreshOutdated) {
		_, err = g.Head(step, string(host))
	}
	if err != nil {
		return "", vmErr(err)
	}
	return e.publishVMHead(ctx, run, host, meta, head)
}

// removeVMCheckout deletes the checkout's disk and identity. Its snapshot
// store keeps the history, detached first: it keeps borrowing the fork
// point from the workspace repository, pinned there, and holds the rest.
func (e *Engine) removeVMCheckout(ctx context.Context, run domain.RunID, checkout, metaPath string) error {
	release, err := e.detachVMStore(ctx, run)
	defer release()
	if err != nil {
		return err
	}
	if err = e.cfg.RemoveCheckout(ctx, checkout); err != nil {
		return fmt.Errorf("gitengine: remove checkout disk of session %s: %w", run, err)
	}
	if err = os.Remove(metaPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: remove session metadata for %s: %w", run, err)
	}
	e.forgetHeldPin(run)
	return nil
}

// VMSyncRoot is where a live overlay of run's checkout is served, when that
// checkout lives in a VM.
func (e *Engine) VMSyncRoot(run domain.RunID) (string, bool) {
	meta, err := e.readRunMeta(run)
	if err != nil || !meta.VM || meta.Target == "" {
		return "", false
	}
	return meta.Target, true
}

// ServeVMSync relays a live overlay's stream, already pinned to the root
// VMSyncRoot names, to the endpoint the VM serves at the checkout.
func (e *Engine) ServeVMSync(ctx context.Context, run domain.RunID, stream io.ReadWriteCloser) error {
	g, err := e.vmGit(ctx, run)
	if err != nil {
		return err
	}
	endpoint, err := g.Sync(ctx, string(run))
	if err != nil {
		return vmErr(err)
	}
	defer func() { _ = endpoint.Close() }()
	// Whichever side ends first closes the other: the VM's endpoint would
	// otherwise wait for a client that left, keeping its sync slot.
	up := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(endpoint, stream)
		up <- copyErr
		_ = endpoint.Close()
	}()
	_, err = io.Copy(stream, endpoint)
	select {
	case upErr := <-up:
		_ = stream.Close()
		return upErr
	default:
	}
	_ = stream.Close()
	_ = endpoint.Close()
	<-up
	return err
}

// detachVMStore is detachSnapshotStore for a session in a VM, whose store
// borrows the workspace repository's objects from the start.
func (e *Engine) detachVMStore(ctx context.Context, run domain.RunID) (release func(), err error) {
	defer func() {
		if err != nil {
			slog.Warn("gitengine: a session's history could not be shared and stays as it was", "run", string(run), "error", err)
		}
	}()
	if release, err = e.lockHistory(ctx, run); err != nil {
		return release, err
	}
	store, repo, err := e.prepareVMDetach(ctx, run)
	if err != nil || store == "" {
		return release, err
	}
	release()
	// Evidence that read the final tree before this removal may still read it.
	keep := func() ([]string, error) {
		meta, metaErr := e.readRunMeta(run)
		if metaErr != nil || meta.FinalTree == "" || !e.hasObject(ctx, store, meta.FinalTree) {
			return nil, metaErr
		}
		return []string{meta.FinalTree}, nil
	}
	release, err = e.shareHistory(ctx, run, store, repo, "", "", keep, e.lockHistory)
	if err != nil {
		return release, fmt.Errorf("gitengine: detach the history of session %s: %w", run, err)
	}
	return release, nil
}

func (e *Engine) prepareVMDetach(ctx context.Context, run domain.RunID) (store, repo string, err error) {
	store, err = e.snapshotStorePath(run)
	if err != nil {
		return "", "", err
	}
	if _, statErr := os.Stat(filepath.Join(store, "HEAD")); errors.Is(statErr, fs.ErrNotExist) {
		return "", "", nil
	} else if statErr != nil {
		return "", "", statErr
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return "", "", err
	}
	if err = e.retainRecordedSnapshotTrees(ctx, meta.Workspace, run, store); err != nil {
		return "", "", err
	}
	repo, err = e.repoPath(meta.Workspace)
	if err != nil {
		return "", "", err
	}
	return store, repo, nil
}
