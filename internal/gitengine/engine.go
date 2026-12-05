// Package gitengine owns all server-side git mechanics: one bare repo per
// workspace, one self-contained local-clone checkout per run, the SSH git
// transport (upload-pack / receive-pack), and the diff-snapshot watcher that
// turns file-change quiescence into run.diff and git.branch events.
//
// It is policy-free glue around the system git binary: checkout GC policy
// lives in the scheduler. RemoveRunCheckout preserves durable diff history;
// RemoveRunHistory is explicit deletion. Source branches are never deleted.
package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitview"
)

var (
	ErrRepoNotFound     = errors.New("gitengine: workspace repo not found")
	ErrCheckoutNotFound = errors.New("gitengine: session checkout not found")
	// ErrRunMetadataNotFound reports a missing server-owned run identity
	// record. Unlike a malformed record, this is a permanently unavailable
	// source after checkout cleanup.
	ErrRunMetadataNotFound = errors.New("gitengine: session metadata not found")
	// ErrInvalidObjectID reports a patch range end that is not a full git
	// object id, or a range with only one end set.
	ErrInvalidObjectID = errors.New("gitengine: not a git object id")
	// ErrSnapshotTreeMissing reports a well-formed tree id that the run's
	// snapshot store no longer holds.
	ErrSnapshotTreeMissing = errors.New("gitengine: retained snapshot history expired or unavailable")
	// ErrSnapshotStorageLimit leaves current files untouched when staging is too large.
	ErrSnapshotStorageLimit = errors.New("gitengine: snapshot input exceeds storage limit")
	// ErrEvidenceStorageLimit reports a capture refused before any retained
	// ref is created because the agent-controlled input is too large or disk
	// headroom is insufficient.
	ErrEvidenceStorageLimit = errors.New("gitengine: evidence storage limit exceeded")
)

// Config configures an Engine. ReposDir and CheckoutsDir are required; the
// rest defaults sensibly.
type Config struct {
	ReposDir          string          // <data>/repos
	CheckoutsDir      string          // <data>/checkouts
	GitPath           string          // "git"
	Bus               events.Bus      // run.diff + git.branch; may be nil in tests
	EventLog          events.EventLog // durable run.diff roots for legacy checkout detachment
	OnBranchPublished func(run domain.RunID, commit string, at time.Time)
	QuietPeriod       time.Duration // default 2s
	MinInterval       time.Duration // default 10s
	MaxInterval       time.Duration // default 60s
	// MirrorFetch is an explicit test seam for local-file mirror remotes.
	// Production leaves it nil; the built-in fetch accepts only HTTPS or SSH.
	MirrorFetch MirrorFetchFunc
	// MirrorResolve optionally replaces DNS resolution for HTTPS
	// mirrors. Production leaves it nil to use the system resolver; tests
	// provide this narrow seam to avoid external DNS.
	MirrorResolve MirrorResolveFunc
	// RemoveCheckout deletes a run checkout tree; nil uses os.RemoveAll.
	RemoveCheckout func(ctx context.Context, path string) error
	// VM, when set, puts every new session checkout on a disk of the
	// session's VM instead of a server directory.
	VM *VM
	// GitConfig is git configuration, each "key=value", that every git the
	// engine runs gets: the git service in a session VM bounds git's memory
	// with it.
	GitConfig []string
	// Relay, when set, receives every snapshot and moved checkout HEAD in
	// place of the bus and the workspace repository: inside a VM, where the
	// git service runs this engine, the server publishes them.
	Relay Relay
	// GitView runs the git that stages or reads a session checkout in a
	// view of that checkout alone (internal/gitview). New fails when git
	// cannot start in one.
	GitView bool
	// TellRun, when set, writes body to a session's inbox, which its page
	// shows and its agent is woken for; a repeat of key adds nothing. It
	// tells a session its commit or branch publish was refused.
	TellRun func(ctx context.Context, run domain.RunID, body, key string) error
}

// ViewError is New's error when git cannot start in a view.
type ViewError struct{ err error }

func (e *ViewError) Error() string { return "gitengine: " + e.err.Error() }

func (e *ViewError) Unwrap() error { return e.err }

// OldKernelError is New's error when the kernel cannot mount the checkouts
// folder following no link, which a view needs. Release is the kernel's
// release from /proc/sys/kernel/osrelease.
type OldKernelError struct {
	Release string
	err     error
}

func (e *OldKernelError) Error() string {
	return fmt.Sprintf("gitengine: %v: the view staging git runs in needs Linux 5.14 or newer; this host runs Linux %s. "+
		"Update the kernel to Linux 5.14 or newer, or turn the view off with `sudo cloudfield-server config set git-view false`; "+
		"the server then runs staging git outside any view, where it reaches every file the server can", e.err, e.Release)
}

func (e *OldKernelError) Unwrap() error { return e.err }

// viewError is New's error for err, from starting git in a view of
// checkouts: an OldKernelError when the helper could not mount checkouts
// following no link, with the release read from osrelease.
func viewError(err error, checkouts, osrelease string) error {
	msg := err.Error()
	if !strings.Contains(msg, "git view: set attributes "+checkouts+": ") ||
		!strings.HasSuffix(msg, ": invalid argument") && !strings.HasSuffix(msg, ": function not implemented") {
		return &ViewError{err: err}
	}
	release, readErr := os.ReadFile(osrelease)
	if readErr != nil {
		return &ViewError{err: fmt.Errorf("%w; read the kernel release: %w", err, readErr)}
	}
	return &OldKernelError{Release: strings.TrimSpace(string(release)), err: err}
}

// Relay passes on what the diff watch of a checkout reports, under the
// checkout's key, and asks the server which of a capture's blob ids the
// workspace repository lacks; start marks a count's first question.
type Relay interface {
	Snapshot(ctx context.Context, key domain.RunID, payload events.RunDiffPayload) error
	BranchMoved(ctx context.Context, key domain.RunID, head string) error
	Missing(ctx context.Context, key domain.RunID, ids []string, start bool) ([]string, error)
}

// runInfo is a watch-registry entry. Entries are created by StartDiffWatch
// and survive StopDiffWatch for the engine's lifetime: they carry the
// workspace scope git.branch events are published under.
type runInfo struct {
	workspace domain.WorkspaceID
	branch    string
	extra     domain.RunID
	scope     domain.WorkspaceID
}

func (i runInfo) events(key domain.RunID) (run domain.RunID, scope, repo domain.WorkspaceID) {
	if i.extra == "" {
		return key, i.workspace, ""
	}
	return i.extra, i.scope, i.workspace
}

// Engine is the git engine. Its exported method set satisfies the
// scheduler's GitEngine and sshd's GitTransport seam interfaces.
type Engine struct {
	cfg           Config
	checkoutsRoot *os.Root
	// noExecDir is an empty folder the server owns, given to work-tree git
	// as its exec path and PATH, so a git it would start finds nothing, and to
	// every git as its home.
	noExecDir string
	// view, when set, starts the git calls given a view in one.
	view     *gitview.Git
	viewRoot string
	// viewWrapper, set by tests only, starts in front of view's helper.
	viewWrapper string
	// readOnlyObjects, set by tests only, keeps a view's checkout objects
	// read-only, as a kernel before Linux 5.14 does.
	readOnlyObjects bool
	mu              sync.Mutex
	watches         map[domain.RunID]watcher
	registry        map[domain.RunID]runInfo
	closed          bool
	// repoInitMu serializes first-touch creation and configuration, including
	// duplicate mirror imports and client transports. It does not cover fetches,
	// pushes, checkouts, or other normal repository operations.
	repoInitMu sync.Mutex
	// fileWriteMu serializes read/compare/replace and bare ref CAS so two
	// browser saves cannot overwrite one another within this engine.
	fileWriteMu sync.Mutex
	// snapshotLocks serialize every writer of a run's persistent snapshot
	// index, including the diff watcher and evidence capture.
	snapshotLocks map[domain.RunID]*sync.Mutex
	// publishLocks run one publish at a time per session. mu guards the map.
	publishLocks map[domain.RunID]*sync.Mutex
	// runStoreLocks holds, under mu, each run's snapshot store locks.
	runStoreLocks map[domain.RunID]*storeLocks
	// captureIDs keeps, under mu, the blob ids of files of at least
	// hashChunk each run's last snapshot preflight read, by path, with the
	// stat they were read at.
	captureIDs map[domain.RunID]map[string]treeEntry
	// repoMaintenanceMu prevents internal repository writers from racing
	// evidence object pruning and repacking.
	repoMaintenanceMu sync.Mutex
	// repoLocks holds one lock per workspace repository. A clone of the
	// repository, which links or copies each object file it lists, and a
	// session's publish, whose objects no ref reaches until it moves the
	// branch (publishPack), hold it shared; the evidence gc, which deletes
	// object files, holds it alone.
	// Nothing waits for it while holding fileWriteMu, repoMaintenanceMu or
	// mu, and nothing holding it waits for those: the gc only tries it under
	// the engine locks (pruneEvidence). mu guards the map.
	repoLocks map[domain.WorkspaceID]*sync.RWMutex
	// repoFences holds, under mu, one fence per workspace repository by
	// directory name: its evidence prune, and the pins and removals of held
	// content in it, take it in turn, after repoMaintenanceMu when they take
	// both. A held pin takes only the fence, so a prune in one workspace
	// delays no other.
	repoFences map[string]chan struct{}
	// heldPins caches, under mu, the objects each session's held pin keeps;
	// a session's set changes only under its repository's fence.
	heldPins map[domain.RunID]map[string]bool
	// recordedPinned names, under mu, by directory name, the workspace
	// repositories whose histories' recorded trees this engine has pinned.
	recordedPinned map[string]bool
	// vmReceiveMu guards vmReceiveReserved, the bytes concurrent receives of
	// VM objects have promised to write but not yet freed. Each receive counts
	// against it so several at once cannot jointly spend past the free-disk
	// floor the way an independent disk.Free check each would.
	vmReceiveMu       sync.Mutex
	vmReceiveReserved int64
	// evidencePrunes holds each workspace's debounced object prune. mu
	// guards it and may be taken under repoLocks, fileWriteMu and
	// repoMaintenanceMu, never the reverse. Close cancels pruneCtx and
	// waits for prunesRunning.
	evidencePrunes     map[domain.WorkspaceID]*evidencePrune
	evidencePruneDelay time.Duration
	pruneCtx           context.Context
	cancelPrunes       context.CancelFunc
	prunesRunning      sync.WaitGroup
	// compactBatchBytes and compactBudget bound CompactWorkspaceRepos.
	compactBatchBytes int64
	compactBudget     time.Duration
	// preparing counts the background preparations of checkout disks. Close
	// waits for them to stop; a build already started outlives them.
	preparing sync.WaitGroup
	// prepareNext is the newest base commit of each workspace whose
	// checkout disks are being prepared. mu guards it.
	prepareNext map[domain.WorkspaceID]string
	// refused is the last publish of each checkout refused at its
	// workspace's bound. mu guards it.
	refused map[domain.RunID]packRefusal
	// publishIdle is how long a publish's pack may stop arriving, and
	// publishIndexing how long it may be indexed once it has arrived.
	publishIdle     time.Duration
	publishIndexing time.Duration
}

// New validates cfg, applies defaults, and creates the repos and checkouts
// directories.
func New(cfg Config) (*Engine, error) {
	if cfg.ReposDir == "" || cfg.CheckoutsDir == "" {
		return nil, errors.New("gitengine: ReposDir and CheckoutsDir are required")
	}
	if cfg.GitPath == "" {
		cfg.GitPath = "git"
	}
	if cfg.QuietPeriod <= 0 {
		cfg.QuietPeriod = 2 * time.Second
	}
	if cfg.MinInterval <= 0 {
		cfg.MinInterval = 10 * time.Second
	}
	if cfg.MaxInterval <= 0 {
		cfg.MaxInterval = 60 * time.Second
	}
	if cfg.RemoveCheckout == nil {
		cfg.RemoveCheckout = func(_ context.Context, path string) error { return os.RemoveAll(path) }
	}
	// A view's git starts in its root, so every path it is given is absolute.
	for _, dir := range []*string{&cfg.ReposDir, &cfg.CheckoutsDir} {
		abs, err := filepath.Abs(*dir)
		if err == nil {
			err = os.MkdirAll(abs, 0o755)
		}
		if err != nil {
			return nil, fmt.Errorf("gitengine: create %s: %w", *dir, err)
		}
		*dir = abs
	}
	checkoutsRoot, err := os.OpenRoot(cfg.CheckoutsDir)
	if err != nil {
		return nil, fmt.Errorf("gitengine: open checkouts root: %w", err)
	}
	noExecDir, err := os.MkdirTemp(filepath.Dir(cfg.CheckoutsDir), ".git-noexec-")
	if err != nil {
		_ = checkoutsRoot.Close()
		return nil, fmt.Errorf("gitengine: create an empty exec folder: %w", err)
	}
	var view *gitview.Git
	var viewRoot string
	if cfg.GitView {
		// The check binds the checkouts folder as a view binds a checkout,
		// so a file system or kernel that refuses that bind fails here and
		// not at a session's first staging.
		var checkouts string
		if checkouts, err = filepath.EvalSymlinks(cfg.CheckoutsDir); err == nil {
			viewRoot, err = os.MkdirTemp(filepath.Dir(cfg.CheckoutsDir), ".git-view-")
		}
		if err == nil {
			view, err = gitview.New(cfg.GitPath, viewRoot, gitview.View{Binds: []gitview.Bind{{Target: cfg.CheckoutsDir, Source: checkouts, NoSymfollow: true}}})
		}
		if err != nil {
			_ = checkoutsRoot.Close()
			_ = os.Remove(noExecDir)
			if viewRoot != "" {
				_ = os.Remove(viewRoot)
			}
			return nil, viewError(err, cfg.CheckoutsDir, "/proc/sys/kernel/osrelease")
		}
	}
	pruneCtx, cancelPrunes := context.WithCancel(context.Background())
	return &Engine{
		cfg:                cfg,
		checkoutsRoot:      checkoutsRoot,
		noExecDir:          noExecDir,
		view:               view,
		viewRoot:           viewRoot,
		watches:            make(map[domain.RunID]watcher),
		registry:           make(map[domain.RunID]runInfo),
		snapshotLocks:      make(map[domain.RunID]*sync.Mutex),
		publishLocks:       make(map[domain.RunID]*sync.Mutex),
		repoLocks:          make(map[domain.WorkspaceID]*sync.RWMutex),
		captureIDs:         make(map[domain.RunID]map[string]treeEntry),
		evidencePrunes:     make(map[domain.WorkspaceID]*evidencePrune),
		heldPins:           make(map[domain.RunID]map[string]bool),
		recordedPinned:     make(map[string]bool),
		repoFences:         make(map[string]chan struct{}),
		evidencePruneDelay: evidencePruneDelay,
		compactBatchBytes:  compactBatchBytes,
		compactBudget:      compactBudget,
		pruneCtx:           pruneCtx,
		cancelPrunes:       cancelPrunes,
		prepareNext:        make(map[domain.WorkspaceID]string),
		refused:            make(map[domain.RunID]packRefusal),
		publishIdle:        publishIdleTimeout,
		publishIndexing:    publishIndexingTimeout,
	}, nil
}

// Close stops all diff watchers and evidence prunes and waits for them to
// finish.
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	watches := make([]watcher, 0, len(e.watches))
	for _, w := range e.watches {
		watches = append(watches, w)
	}
	e.watches = make(map[domain.RunID]watcher)
	e.mu.Unlock()
	e.cancelPrunes()
	for _, w := range watches {
		w.stop(false)
	}
	e.prunesRunning.Wait()
	e.preparing.Wait()
	err := os.Remove(e.noExecDir)
	if e.viewRoot != "" {
		err = errors.Join(err, os.Remove(e.viewRoot))
	}
	if e.checkoutsRoot != nil {
		err = errors.Join(err, e.checkoutsRoot.Close())
	}
	return err
}

// InitWorkspaceRepo creates the workspace's bare repo (git init --bare) and
// applies the repo settings every workspace repo must have (reflogs, the
// run-branch update hook); idempotent, so pre-existing repos converge on
// first touch. Content arrives through client ReceivePack or an explicitly
// configured source mirror; neither path requires a server restart.
func (e *Engine) InitWorkspaceRepo(ctx context.Context, ws domain.WorkspaceID) (string, error) {
	path, err := e.repoPath(ws)
	if err != nil {
		return "", err
	}
	e.repoInitMu.Lock()
	defer e.repoInitMu.Unlock()
	if !isBareRepo(path) {
		if _, err := e.git(ctx, "", "init", "--bare", "--initial-branch=main", path); err != nil {
			return "", err
		}
	}
	if err := e.configureWorkspaceRepo(ctx, path); err != nil {
		return "", err
	}
	return path, nil
}

// RemoveWorkspaceRepo removes all branches and private refs after the server
// has fenced workspace admission and purged its run artifacts. Diff history
// of other workspaces' sessions that borrows from it, an extra repository's,
// gets its own copy first.
func (e *Engine) RemoveWorkspaceRepo(ctx context.Context, ws domain.WorkspaceID) error {
	repo, err := e.repoPath(ws)
	if err != nil {
		return err
	}
	e.fileWriteMu.Lock()
	defer e.fileWriteMu.Unlock()
	e.repoMaintenanceMu.Lock()
	defer e.repoMaintenanceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.unshareHistory(ctx, repo); err != nil {
		return err
	}
	// Moved out of the repositories first, so a removal that stops halfway
	// leaves nothing history could borrow part of a fork point from.
	removed := repo + ".removed"
	if err := os.RemoveAll(removed); err != nil {
		return fmt.Errorf("gitengine: remove workspace repository: %w", err)
	}
	if err := os.Rename(repo, removed); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gitengine: remove workspace repository: %w", err)
	}
	if err := os.RemoveAll(removed); err != nil {
		return fmt.Errorf("gitengine: remove workspace repository: %w", err)
	}
	if e.cfg.VM != nil && e.cfg.VM.Disks != nil {
		if err := e.cfg.VM.Disks.ForgetCheckoutDisks(string(ws)); err != nil {
			return fmt.Errorf("gitengine: remove workspace repository: %w", err)
		}
	}
	e.mu.Lock()
	for run, info := range e.registry {
		if info.workspace == ws {
			delete(e.registry, run)
		}
	}
	e.mu.Unlock()
	return nil
}

// updateHook is installed as hooks/update in every workspace bare repo. Run
// branches are server-owned artifacts: a client push may create or
// fast-forward refs/heads/aether/run-* or refs/heads/cloudfield/run-* but
// never rewrite one. Deletions are
// refused wholesale by receive.denyDeletes (transport.go). Update hooks only
// fire under receive-pack, so PublishRunBranch's direct ref update in the bare
// repo rewrites run branches unimpeded.
const updateHook = `#!/bin/sh
# Installed by Cloudfield; do not edit - rewritten when the workspace is touched.
refname="$1" oldrev="$2" newrev="$3"
case "$refname" in
refs/aether/*)
	echo "cloudfield: rejected write to protected ref $refname: mirror refs are owned by the Cloudfield server" >&2
	exit 1
	;;
esac
mirrorbase="$(git config --local --get aether.mirror.base 2>/dev/null || true)"
if [ -n "$mirrorbase" ] && [ "$refname" = "$mirrorbase" ]; then
	echo "cloudfield: rejected write to protected ref $refname: this mirrored base is owned by the upstream; use the configured upstream to update it" >&2
	exit 1
fi
case "$refname" in refs/heads/aether/run-* | refs/heads/cloudfield/run-*) ;; *) exit 0 ;; esac
zero="0000000000000000000000000000000000000000"
[ "$oldrev" = "$zero" ] && exit 0 # branch creation is allowed
[ "$newrev" = "$zero" ] && exit 0 # deletion: receive.denyDeletes decides
git merge-base --is-ancestor "$oldrev" "$newrev" && exit 0
echo "cloudfield: rejected non-fast-forward push to $refname: session branches are owned by the Cloudfield server" >&2
exit 1
`

// configureWorkspaceRepo idempotently applies required workspace-repo
// settings: core.logAllRefUpdates=true (bare repos disable reflogs by
// default, making forced ref rewrites unrecoverable), transfer.hideRefs
// for Aether-owned refs, and the run-branch protection update hook. Checks
// before writing so the steady state is read-only: InitWorkspaceRepo runs on
// every transport touch and concurrent pushes must not race a hook rewrite or
// a git-config lock.
func (e *Engine) configureWorkspaceRepo(ctx context.Context, repo string) error {
	if v, _ := e.git(ctx, repo, "config", "--type=bool", "core.logAllRefUpdates"); v != "true" {
		if _, err := e.git(ctx, repo, "config", "core.logAllRefUpdates", "true"); err != nil {
			return err
		}
	}
	hideRefs, _ := e.git(ctx, repo, "config", "--get-all", "transfer.hideRefs")
	hasMirrorHide := false
	for _, value := range strings.Split(hideRefs, "\n") {
		if strings.TrimSpace(value) == "refs/aether" {
			hasMirrorHide = true
			break
		}
	}
	if !hasMirrorHide {
		if _, err := e.git(ctx, repo, "config", "--add", "transfer.hideRefs", "refs/aether"); err != nil {
			return err
		}
	}
	hook := filepath.Join(repo, "hooks", "update")
	if cur, err := os.ReadFile(hook); err == nil && string(cur) == updateHook {
		if fi, err := os.Stat(hook); err == nil && fi.Mode().Perm()&0o100 != 0 {
			return nil
		}
	}
	// Install atomically: a concurrent receive-pack must never exec a
	// half-written hook.
	tmp, err := os.CreateTemp(filepath.Dir(hook), "update-*.tmp")
	if err != nil {
		return fmt.Errorf("gitengine: write update hook: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(updateHook); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gitengine: write update hook: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gitengine: write update hook: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("gitengine: write update hook: %w", err)
	}
	if err := os.Rename(tmp.Name(), hook); err != nil {
		return fmt.Errorf("gitengine: write update hook: %w", err)
	}
	return nil
}

// adoptDefaultBranch points a bare repo's HEAD at an existing branch when
// HEAD is still unborn, so clones of a freshly imported workspace check out
// the imported default branch whatever the client called it. Prefers
// main/master, else the first branch.
func (e *Engine) adoptDefaultBranch(ctx context.Context, repo string) {
	head, err := e.git(ctx, repo, "symbolic-ref", "HEAD")
	if err != nil {
		return
	}
	if _, resolveErr := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", head); resolveErr == nil {
		return // HEAD already points at a real branch
	}
	refs, err := e.git(ctx, repo, "for-each-ref", "--format=%(refname)", "refs/heads")
	if err != nil || refs == "" {
		return
	}
	branches := strings.Split(refs, "\n")
	target := branches[0]
	for _, want := range []string{"refs/heads/main", "refs/heads/master"} {
		if slices.Contains(branches, want) {
			target = want
			break
		}
	}
	_, _ = e.git(ctx, repo, "symbolic-ref", "HEAD", target)
}

// repoPath validates ws and returns the bare repo path without checking
// existence.
func (e *Engine) repoPath(ws domain.WorkspaceID) (string, error) {
	if err := validateID(string(ws)); err != nil {
		return "", fmt.Errorf("gitengine: workspace id %q: %w", ws, err)
	}
	return filepath.Join(e.cfg.ReposDir, string(ws)+".git"), nil
}

// existingRepoPath is repoPath plus an existence check.
func (e *Engine) existingRepoPath(ws domain.WorkspaceID) (string, error) {
	path, err := e.repoPath(ws)
	if err != nil {
		return "", err
	}
	if !isBareRepo(path) {
		return "", fmt.Errorf("%w: %s", ErrRepoNotFound, ws)
	}
	return path, nil
}

func (e *Engine) repoLock(ws domain.WorkspaceID) *sync.RWMutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	lock := e.repoLocks[ws]
	if lock == nil {
		lock = &sync.RWMutex{}
		e.repoLocks[ws] = lock
	}
	return lock
}

// checkoutPath validates run and returns the checkout path without checking
// existence.
func (e *Engine) checkoutPath(run domain.RunID) (string, error) {
	if err := validateID(string(run)); err != nil {
		return "", fmt.Errorf("gitengine: session id %q: %w", run, err)
	}
	return filepath.Join(e.cfg.CheckoutsDir, string(run)), nil
}

// existingCheckoutPath is checkoutPath plus an existence check.
func (e *Engine) existingCheckoutPath(run domain.RunID) (string, error) {
	path, err := e.checkoutPath(run)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("gitengine: session checkout %s: %w", run, err)
	}
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: %s", ErrCheckoutNotFound, run)
	}
	return path, nil
}
func isBareRepo(path string) bool {
	root, err := os.Lstat(path)
	if err != nil || !root.IsDir() || root.Mode()&os.ModeSymlink != 0 {
		return false
	}
	fi, err := os.Lstat(filepath.Join(path, "HEAD"))
	return err == nil && fi.Mode().IsRegular()
}

// validateID rejects identifiers that could escape the engine's directories
// or otherwise misbehave as a single path element.
func validateID(id string) error {
	if id == "" || len(id) > 128 {
		return errors.New("invalid id")
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.':
		default:
			return errors.New("invalid id")
		}
	}
	if id[0] == '.' || id[0] == '-' || strings.Contains(id, "..") {
		return errors.New("invalid id")
	}
	return nil
}

// git runs a git command with a sanitized environment. Every invocation
// passes -c safe.directory=* to neutralize mixed-ownership checks on
// container-written checkouts. dir may be empty. Returns trimmed stdout.
func (e *Engine) git(ctx context.Context, dir string, args ...string) (string, error) {
	return e.gitIn(ctx, dir, e.gitEnv(), args...)
}

// gitIn is git with the environment chosen by the caller, for operations
// that need more neutralized than the baseline (CommitAll).
func (e *Engine) gitIn(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	argv := append([]string{"-c", "safe.directory=*"}, args...)
	if dir != "" {
		argv = append([]string{"-C", dir}, argv...)
	}
	cmd, err := e.repoCommand(ctx, dir, argv...)
	if err != nil {
		return "", err
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("gitengine: git %s: %w: %s",
			strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// gitCommand is git with args, in view when the engine runs git in views
// and view is set.
func (e *Engine) gitCommand(ctx context.Context, view *gitview.View, args ...string) *exec.Cmd {
	if view == nil || e.view == nil {
		return exec.CommandContext(ctx, e.cfg.GitPath, args...)
	}
	cmd := e.view.Command(ctx, *view, args...)
	if e.viewWrapper != "" {
		cmd.Path, cmd.Args = e.viewWrapper, append([]string{e.viewWrapper}, cmd.Args[1:]...)
	}
	return cmd
}

// gitEnv is the sanitized environment for every git invocation: PATH for
// tool discovery, no user or system config, attribute or ignore files, the
// engine's empty folder as HOME and XDG_CONFIG_HOME, no inherited GIT_*
// variables; the configuration it adds is Config.GitConfig, then settings,
// then the two that turn off automatic maintenance and the two that turn off
// the user-level attribute and ignore files.
//
// GIT_TERMINAL_PROMPT stops git itself from asking; the askpass pair stops
// ssh-keygen from asking. A member home is agent-writable, so the signing
// key CommitAll is handed can be a passphrase-protected one, and without
// these the server blocks on /dev/tty forever whenever it was started from
// a terminal.
//
// A fetch or push runs git maintenance, which takes objects/maintenance.lock
// and repacks. git 2.56 runs it detached, so it outlives the fetch, and a
// concurrent clone --local of that repository fails to link a file it
// removes. git 2.43's receive-pack runs gc --auto itself unless
// receive.autoGC is false. These come last so Config.GitConfig and the
// caller's settings cannot turn them back on; CompactWorkspaceRepos packs
// loose objects at server start instead.
func (e *Engine) gitEnv(settings ...string) []string {
	return append([]string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + e.noExecDir,
		"XDG_CONFIG_HOME=" + e.noExecDir,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"SSH_ASKPASS=/bin/false",
		"SSH_ASKPASS_REQUIRE=force",
		"LC_ALL=C",
	}, ConfigEnv(slices.Concat(e.cfg.GitConfig, settings, []string{"maintenance.auto=false", "receive.autoGC=false",
		"core.attributesFile=" + os.DevNull, "core.excludesFile=" + os.DevNull}))...)
}

// ConfigEnv gives git the settings, each "key=value", through its
// environment, as git -c does on a command line.
func ConfigEnv(settings []string) []string {
	if len(settings) == 0 {
		return nil
	}
	env := []string{"GIT_CONFIG_COUNT=" + strconv.Itoa(len(settings))}
	for i, setting := range settings {
		key, value, _ := strings.Cut(setting, "=")
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+key, "GIT_CONFIG_VALUE_"+n+"="+value)
	}
	return env
}

// publishBranch emits git.branch for a run whose branch tip moved from
// previous (empty for a new branch), scoped to the workspace recorded in the
// watch registry or the run metadata sidecar. The callback records the commit
// metadata even when no event bus is configured.
func (e *Engine) publishBranch(ctx context.Context, key domain.RunID, previous, commit string) {
	e.mu.Lock()
	info, ok := e.registry[key]
	e.mu.Unlock()
	if !ok {
		meta, err := e.readRunMeta(key)
		if err != nil {
			return
		}
		info = runInfo{workspace: meta.Workspace, branch: meta.Branch}
		if parent, extra := domain.ParentRun(key); extra {
			info.extra, info.scope = parent, meta.Workspace
		}
	}
	run, scope, repo := info.events(key)
	if e.cfg.Bus != nil {
		forced := false
		if previous != "" {
			if repoPath, repoErr := e.existingRepoPath(info.workspace); repoErr == nil {
				_, ancestorErr := e.git(ctx, repoPath, "merge-base", "--is-ancestor", previous, commit)
				var exit *exec.ExitError
				forced = errors.As(ancestorErr, &exit) && exit.ExitCode() == 1
			}
		}
		_, err := e.cfg.Bus.Publish(ctx, events.Event{
			WorkspaceID: scope,
			RunID:       run,
			Payload: events.GitBranchPayload{
				WorkspaceID: info.workspace,
				Repo:        repo,
				Branch:      info.branch,
				Commit:      commit,
				Previous:    previous,
				Forced:      forced,
			},
		})
		if err != nil {
			slog.Warn("gitengine: publish branch event failed", "run", string(key), "error", err)
		}
	}
	if e.cfg.OnBranchPublished != nil && info.extra == "" {
		e.cfg.OnBranchPublished(key, commit, time.Now())
	}
}
