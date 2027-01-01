package gitengine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// captureManifest is one checkout's files as a stopped sandbox held them:
// Tree is git add -A over a copy of its index, on Head. Checkouts is every
// checkout of the session, so one manifest shows whether a set is whole,
// and Carry the manifest of the git work listed beside it. Ref is the
// workspace branch the session published to and Tip what it held, the only
// state of it a release may move.
type captureManifest struct {
	artifact.Capture
	Checkout  domain.RunID       `json:"checkout"`
	Checkouts []domain.RunID     `json:"checkouts"`
	Workspace domain.WorkspaceID `json:"workspace"`
	Base      string             `json:"base"`
	Head      carriedRef         `json:"head"`
	Tree      string             `json:"tree"`
	Carry     string             `json:"carry"`
	Ref       string             `json:"ref"`
	Tip       string             `json:"tip,omitempty"`
	// State is the point of the state disk a save goes with, and LeftOut
	// the work in the checkout that it does not hold.
	State   artifact.Digest `json:"state,omitzero"`
	LeftOut []string        `json:"left_out,omitempty"`
	// Conversation is the agent's conversation that State's disk holds.
	Conversation string `json:"conversation,omitempty"`
}

const (
	// capturePins, in a session's private archive, holds under each capture
	// manifest's digest its tree and, once a release built it, its commit.
	capturePins   = "refs/cloudfield/capture/"
	captureTree   = "/tree"
	captureCommit = "/commit"
	// carryFinal, among a carry's pins, is the commit a release made of the
	// capture the carry was listed in: the next checkout's carried HEAD.
	carryFinal = "/final"
	// capturePartial names, beside carryLatest, the newest save that left
	// work out, until one that holds all is finished.
	capturePartial = "partial"
)

var (
	errInvalidCapture = errors.New("invalid capture manifest")
	errDamagedPartial = errors.New("damaged partial save")
	errCaptureChanged = errors.New("the checkout changed while it was captured")
	// ErrCaptureStale refuses a proof that a later capture or carry of the
	// same checkout replaced.
	ErrCaptureStale = errors.New("gitengine: a later capture replaced this proof")
	// ErrCapturePublishBound means the pack was refused at its final
	// limit. A release can park the disks instead of retrying the pack.
	ErrCapturePublishBound = errors.New("gitengine: the saved changes exceed the publish limit")
	// ErrNoCapturedCommit refuses a fetch from a released session that left
	// no commit for the receipt shown.
	ErrNoCapturedCommit = errors.New("gitengine: the released session left no commit for this receipt")
)

func capturePrefix(key domain.RunID) string {
	return capturePins + string(key) + "/"
}

func captureDir(archive string, key domain.RunID) string {
	return filepath.Join(archive, "capture", string(key))
}

// captureCheckouts is run's recorded inventory: its own checkout, then each
// extra repository's, with the workspace of each.
func captureCheckouts(run *domain.Run) ([]domain.RunID, map[domain.RunID]domain.WorkspaceID, error) {
	keys := []domain.RunID{run.ID}
	workspaces := map[domain.RunID]domain.WorkspaceID{run.ID: run.WorkspaceID}
	for _, extra := range run.Extras {
		if _, dup := workspaces[extra.Key]; dup || extra.Key == "" {
			return nil, nil, fmt.Errorf("gitengine: session %s has an invalid checkout inventory", run.ID)
		}
		keys = append(keys, extra.Key)
		workspaces[extra.Key] = extra.WorkspaceID
	}
	return keys, workspaces, nil
}

func sameCapture(a, b artifact.Capture) bool {
	return a.Run == b.Run && a.Generation == b.Generation && a.Wake == b.Wake && a.At.Equal(b.At) && a.Live == b.Live && a.Clean == b.Clean
}

func receiptDigest(digest string) (d artifact.Digest, err error) {
	return d, d.UnmarshalText([]byte(digest))
}

// CaptureWork copies, for each checkout of run, the tree of its files and
// its git work into the session's private archive, and returns a tree and a
// carry proof for each: candidates, which only a durable record with the
// same sandbox state makes receipts. The caller holds the session's
// processes still. Nothing is committed and no ref or index of a checkout
// is written. Any checkout that cannot be proven returns no proofs.
func (e *Engine) CaptureWork(ctx context.Context, run *domain.Run, c artifact.Capture) ([]artifact.Receipt, error) {
	return e.captureWork(ctx, run, c, nil)
}

func (e *Engine) captureWork(ctx context.Context, run *domain.Run, c artifact.Capture, counts *CaptureBytes) ([]artifact.Receipt, error) {
	if !e.cfg.CarryGitWork {
		return nil, fmt.Errorf("gitengine: capture session %s: this server does not carry git work", run.ID)
	}
	if c.Run != run.ID || c.Generation != run.VMGeneration || c.Generation < 0 || c.Wake == 0 || c.At.IsZero() || c.Live {
		return nil, fmt.Errorf("gitengine: capture session %s: the capture does not name its stopped sandbox", run.ID)
	}
	c.At = c.At.UTC()
	keys, workspaces, err := captureCheckouts(run)
	if err != nil {
		return nil, err
	}
	var receipts []artifact.Receipt
	for _, key := range keys {
		proofs, _, captureErr := e.captureCheckout(ctx, key, workspaces[key], keys, c, nil, counts)
		if captureErr != nil {
			return nil, fmt.Errorf("gitengine: capture checkout %s: %w", key, captureErr)
		}
		receipts = append(receipts, proofs...)
	}
	return receipts, ctx.Err()
}

// SavedState is the state disk a save goes with. Keep is told the points of
// every disk the kept saves go with, before a save replaces another and
// after it did: those are kept until it is told otherwise.
type SavedState struct {
	Point artifact.Digest
	Keep  func(points ...artifact.Digest) error
	// Conversation is the agent's conversation the disk holds.
	Conversation string
}

// SaveRunning is CaptureWork for a session that goes on running: what its
// next checkout is made from if its machine is lost (RestoreWorkerGit),
// together with the state disk of state. A change made during the copy is
// left for the next save. It gives no receipt, so nothing is ever removed
// on its word, and answers what it left out: work of a kind no carry takes,
// which refuses no save. A save that left work out is kept beside the last
// one that did not, and never in its place.
func (e *Engine) SaveRunning(ctx context.Context, run *domain.Run, c artifact.Capture, state SavedState) (leftOut []string, err error) {
	if !e.cfg.CarryGitWork {
		return nil, fmt.Errorf("gitengine: save session %s: this server does not carry git work", run.ID)
	}
	if c.Run != run.ID || c.Generation != run.VMGeneration || c.Generation < 1 || c.At.IsZero() || !c.Live || len(run.Extras) != 0 {
		return nil, fmt.Errorf("gitengine: save session %s: the save does not name its running sandbox", run.ID)
	}
	c.At = c.At.UTC()
	if err = e.compactArchive(ctx, run); err != nil {
		return nil, fmt.Errorf("gitengine: save session %s: %w", run.ID, err)
	}
	_, leftOut, err = e.captureCheckout(ctx, run.ID, run.WorkspaceID, []domain.RunID{run.ID}, c, &state, nil)
	if err != nil {
		return nil, fmt.Errorf("gitengine: save session %s: %w", run.ID, err)
	}
	return leftOut, nil
}

// dropUnfinished drops from key's archive what a capture that failed left,
// which no later one would. The finished captures keep their carries, also
// where a later carry is current.
func (e *Engine) dropUnfinished(ctx context.Context, archive string, key domain.RunID) error {
	digests, finished, err := finishedCaptures(archive, key)
	if errors.Is(err, errDamagedPartial) {
		// Keep the damaged marker until replacement, but still drop the
		// pins of failed retries so they cannot fill the archive.
		raw, readErr := os.ReadFile(filepath.Join(captureDir(archive, key), capturePartial))
		if readErr != nil {
			return readErr
		}
		digests = append(digests, string(raw))
	} else if err != nil {
		return err
	}
	carries := make([]string, 0, len(finished))
	for _, m := range finished {
		carries = append(carries, m.Carry)
	}
	return errors.Join(
		e.pruneUnissued(ctx, archive, carryPrefix(key), carryDir(archive, key), carries...),
		e.pruneUnissued(ctx, archive, capturePrefix(key), captureDir(archive, key), digests...),
	)
}

// namedCapture distinguishes an absent pointer from a missing manifest.
// Only a damaged partial can be replaced without first reading it.
func namedCapture(archive string, key domain.RunID, name string) (string, captureManifest, error) {
	raw, err := os.ReadFile(filepath.Join(captureDir(archive, key), name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", captureManifest{}, nil
	}
	if err != nil {
		return "", captureManifest{}, err
	}
	digest := string(raw)
	m, err := readCapture(archive, key, digest)
	if err == nil && (name == capturePartial) != (len(m.LeftOut) != 0) {
		err = fmt.Errorf("%w: the manifest does not belong under %s", errInvalidCapture, name)
	}
	if err != nil {
		if name == capturePartial && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, errInvalidCapture)) {
			return "", captureManifest{}, fmt.Errorf("%w: %v", errDamagedPartial, err)
		}
		return "", captureManifest{}, fmt.Errorf("gitengine: read the %s save of session %s: %v", name, key, err)
	}
	return digest, m, nil
}

// finishedCaptures reads the whole save first so an error in the partial
// still leaves the whole save available.
func finishedCaptures(archive string, key domain.RunID) (digests []string, finished []captureManifest, err error) {
	for _, name := range []string{carryLatest, capturePartial} {
		digest, m, readErr := namedCapture(archive, key, name)
		if readErr != nil {
			return digests, finished, readErr
		}
		if digest != "" {
			digests, finished = append(digests, digest), append(finished, m)
		}
	}
	return digests, finished, nil
}

// statesOf is the points the saves among finished go with.
func statesOf(finished []captureManifest) (points []artifact.Digest) {
	for _, m := range finished {
		if m.State != (artifact.Digest{}) {
			points = append(points, m.State)
		}
	}
	return points
}

// compactPacks is how many packs a session's archive gathers before they
// are made one.
const compactPacks = 8

// compactArchive keeps run's private archive at what its refs reach: each
// save adds a pack, and drops the refs of the save before it. The packs are
// made one once there are compactPacks of them or they hold more than one
// pack may. An archive that then still holds more than two may takes no
// save. The workspace's lock keeps every writer and reader of the archive
// out meanwhile.
func (e *Engine) compactArchive(ctx context.Context, run *domain.Run) error {
	repo, err := e.existingRepoPath(run.WorkspaceID)
	if err != nil {
		return err
	}
	archive := savedRepo(repo, run.ID)
	if !isBareRepo(archive) {
		return nil
	}
	meta, err := e.readRunMeta(run.ID)
	if err != nil {
		return err
	}
	bound, err := e.carryBound(ctx, repo, meta)
	if err != nil {
		return err
	}
	if err = e.dropUnfinished(ctx, archive, run.ID); err != nil {
		return err
	}
	packs, size, err := archiveSize(archive)
	if err != nil || packs < compactPacks && size <= bound {
		return err
	}
	lock := e.repoLock(run.WorkspaceID)
	lock.Lock()
	err = e.repackArchive(ctx, archive, meta.Base)
	lock.Unlock()
	if err != nil {
		return fmt.Errorf("compact its archive: %w", err)
	}
	if _, size, err = archiveSize(archive); err == nil && size/2 > bound {
		err = fmt.Errorf("%w: what it saved holds %d bytes, over twice the limit of %s", ErrSnapshotStorageLimit, size, describeBound(bound))
	}
	return err
}

// Only the fork is pinned in the workspace. Everything else the archive
// reaches needs its own copy, even while the workspace has it too.
func (e *Engine) repackArchive(ctx context.Context, archive, fork string) error {
	objects := filepath.Join(archive, "objects")
	// Every incoming pack holds the shared workspace lock. Under the
	// exclusive lock only transfers interrupted by a restart remain.
	entries, err := os.ReadDir(objects)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "tmp_objdir-incoming-") {
			if err = os.RemoveAll(filepath.Join(objects, entry.Name())); err != nil {
				return err
			}
		}
	}
	dir := filepath.Join(objects, "pack")
	old, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	// An interrupted pack-objects can leave its temporary pack behind.
	for _, entry := range old {
		if strings.HasPrefix(entry.Name(), "tmp_pack_") || strings.HasPrefix(entry.Name(), "tmp_idx_") {
			if err = removeFile(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	out, err := e.gitInput(ctx, archive, e.gitEnv(), []byte("^"+fork+"\n"),
		"pack-objects", "--quiet", "--revs", "--all", filepath.Join(dir, "pack"))
	if err != nil {
		return err
	}
	if err = e.syncUnder(archive, dir); err != nil {
		return err
	}
	// The replacement may have the same name as an old pack. An
	// interrupted cleanup may have left only an index behind.
	keep := strings.Fields(out)
	for _, entry := range old {
		name := entry.Name()
		ext := filepath.Ext(name)
		id, ok := strings.CutPrefix(strings.TrimSuffix(name, ext), "pack-")
		if !ok || !validObjectID(id) || !slices.Contains(packExtensions, ext) || slices.Contains(keep, id) {
			continue
		}
		if err = removeFile(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	_, err = e.git(ctx, archive, "prune-packed")
	return err
}

// archiveSize is how many packs archive has, and the bytes of its objects.
func archiveSize(archive string) (packs int, size int64, err error) {
	err = filepath.WalkDir(filepath.Join(archive, "objects"), func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		info, infoErr := d.Info()
		if errors.Is(infoErr, fs.ErrNotExist) {
			return nil
		}
		if infoErr != nil {
			return infoErr
		}
		if filepath.Ext(path) == ".pack" {
			packs++
		}
		size += info.Size()
		return nil
	})
	return packs, size, err
}

// LastSave is when run's work was last captured whole, running or stopped,
// and the zero time where it never was. A capture is named the latest only
// once all of it is on disk.
func (e *Engine) LastSave(_ context.Context, run *domain.Run) (time.Time, error) {
	repo, err := e.repoPath(run.WorkspaceID)
	if err != nil {
		return time.Time{}, err
	}
	archive := savedRepo(repo, run.ID)
	_, m, err := namedCapture(archive, run.ID, carryLatest)
	return m.At, err
}

// SavedWork is a save a session whose machine is gone can go on from. Digest
// names it, and is empty for none. State is the point of the state disk it
// goes with, where it names one, Conversation the agent's conversation in
// that disk, and LeftOut the work the save does not hold.
type SavedWork struct {
	Digest       string
	Generation   int64
	At           time.Time
	State        artifact.Digest
	Conversation string
	LeftOut      []string
}

// LastSaved is the last whole save of run, and one that left work out where
// there is no other.
func (e *Engine) LastSaved(run *domain.Run) (SavedWork, error) {
	repo, err := e.existingRepoPath(run.WorkspaceID)
	if err != nil {
		return SavedWork{}, err
	}
	digests, finished, err := finishedCaptures(savedRepo(repo, run.ID), run.ID)
	if len(digests) == 0 || err != nil && !errors.Is(err, errDamagedPartial) {
		return SavedWork{}, err
	}
	m := finished[0]
	return SavedWork{Digest: digests[0], Generation: m.Generation, At: m.At, State: m.State, Conversation: m.Conversation, LeftOut: m.LeftOut}, nil
}

// PublishedSave is where the files of a save are. Commit holds them, and is
// the commit run's branch is at for no save. Beside is empty while the
// branch is at Commit, and else the ref of the session's next checkout that
// holds it, since the branch has commits of its own.
type PublishedSave struct{ Commit, Beside string }

// PublishSaved makes run's branch what the save digest, one LastSaved gave,
// holds, as PublishCaptured does for a proof, for a session whose machine is
// gone: a commit of the saved files on the saved HEAD, in message's name.
// The git work saved with the files is what the session's next checkout
// gets. It moves the branch only forward from where the save found it.
// Asked again it answers the same.
func (e *Engine) PublishSaved(ctx context.Context, run *domain.Run, digest, message string, author domain.GitIdentity, signingKey []byte) (PublishedSave, error) {
	fail := func(err error) (PublishedSave, error) {
		return PublishedSave{}, fmt.Errorf("gitengine: publish the last save of session %s: %w", run.ID, err)
	}
	c := captured{key: run.ID, digest: digest}
	var err error
	c.meta, err = e.readRunMeta(run.ID)
	if errors.Is(err, ErrRunMetadataNotFound) {
		// A start that failed removed the checkout and its identity. Its row
		// has what a reopen makes it from again.
		c.meta, err = runMeta{Base: run.BaseCommit, Branch: run.Branch, WorkingBranch: run.WorkingBranch, BaseBranch: run.BaseBranch, Workspace: run.WorkspaceID, VM: true}, nil
	}
	if err != nil {
		return fail(err)
	}
	if c.meta.Workspace != run.WorkspaceID || c.meta.Spare || c.meta.Branch == "" || len(run.Extras) != 0 {
		return fail(errors.New("its record is not of the session's one checkout"))
	}
	if c.repo, err = e.existingRepoPath(run.WorkspaceID); err != nil {
		return fail(err)
	}
	c.archive = savedRepo(c.repo, run.ID)
	_, ref, err := publishRefs(run.ID, c.meta)
	if err != nil {
		return fail(err)
	}
	if digest == "" {
		tip, tipErr := e.refTip(ctx, c.repo, ref)
		if tipErr != nil {
			return fail(tipErr)
		}
		return PublishedSave{Commit: cmp.Or(tip, c.meta.Base)}, ctx.Err()
	}
	if c.m, err = e.verifiedCapture(ctx, run.ID, c.archive, digest); err != nil {
		return fail(err)
	}
	if c.m.Workspace != run.WorkspaceID || c.m.Base != c.meta.Base {
		return fail(errors.New("it is of another checkout"))
	}
	if err = writeDurable(filepath.Join(carryDir(c.archive, run.ID), carryLatest), []byte(c.m.Carry)); err != nil {
		return fail(err)
	}
	commit, err := e.capturedCommit(ctx, c, message, author, signingKey)
	if err == nil {
		err = e.publishCapturedCommit(ctx, c, commit)
	}
	if err != nil {
		return fail(err)
	}
	tip, err := e.refTip(ctx, c.repo, ref)
	if err != nil {
		return fail(err)
	}
	if tip == commit {
		return PublishedSave{Commit: commit}, ctx.Err()
	}
	return PublishedSave{Commit: commit, Beside: carriedRoot + c.m.Carry[:12] + "/HEAD"}, ctx.Err()
}

// stageCapture stages key's checkout as a commit of its files would, over a
// copy of its index, and installs nothing.
func (e *Engine) stageCapture(ctx context.Context, key domain.RunID, meta runMeta) (guest.CommitStage, error) {
	var stage guest.CommitStage
	if meta.VM {
		g, err := e.vmGit(ctx, key)
		if err != nil {
			return stage, err
		}
		if stage, err = g.StageCommit(ctx, string(key)); err != nil {
			return stage, vmErr(err)
		}
	} else {
		tree, head, before, err := e.StageCommit(ctx, key)
		if err != nil {
			return stage, err
		}
		stage = guest.CommitStage{Tree: tree, Head: head, Index: before.Tree, IndexError: before.Problem}
	}
	if stage.IndexError != "" {
		return stage, fmt.Errorf("%w: %s", ErrStagingUnkept, stage.IndexError)
	}
	for _, id := range []string{stage.Tree, stage.Head, stage.Index} {
		if !validObjectID(id) {
			return stage, fmt.Errorf("%w: session %s staged %q", ErrInvalidObjectID, key, id)
		}
	}
	return stage, nil
}

func (e *Engine) captureCheckout(ctx context.Context, key domain.RunID, ws domain.WorkspaceID, keys []domain.RunID, c artifact.Capture, state *SavedState, counts *CaptureBytes) (proofs []artifact.Receipt, leftOut []string, err error) {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return nil, nil, err
	}
	if meta.Workspace != ws || meta.Spare {
		return nil, nil, errors.New("workspace or checkout changed")
	}
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return nil, nil, err
	}
	found, checked, err := e.uncarried(ctx, key)
	if err != nil {
		return nil, nil, err
	}
	if !checked {
		return nil, nil, errors.New("its checkout could not be listed")
	}
	for _, w := range found {
		switch {
		case slices.Contains(carriedKinds, w.Kind):
		case c.Live:
			leftOut = append(leftOut, describeUncarried(w))
		default:
			return nil, nil, fmt.Errorf("it holds work no carry takes: %s", describeUncarried(w))
		}
	}
	stage, err := e.stageCapture(ctx, key, meta)
	if c.Live && errors.Is(err, ErrStagingUnkept) {
		// An index with conflicts is no tree. The files are, with the
		// conflicts as they read in them.
		leftOut = append(leftOut, "what is staged, since the index has conflicts")
		stage.Index, stage.IndexError, err = stage.Tree, "", nil
	}
	if err != nil {
		return nil, nil, err
	}
	// As a commit of the files records it: the index when the files' tree
	// is another, else what an earlier commit on this HEAD found.
	listed := meta
	switch {
	case stage.Index != stage.Tree:
		listed.Staged = stage.Index
	case stage.Head != meta.StagedHead:
		listed.Staged = ""
	}
	archive := savedRepo(repo, vmOf(key))
	dir := captureDir(archive, key)
	if err = e.dropUnfinished(ctx, archive, key); err != nil {
		return nil, nil, err
	}
	var transfer *captureTransfer
	if counts != nil {
		prior, priorErr := e.captureHaves(ctx, key, archive, keys, meta, c)
		if priorErr != nil {
			return nil, nil, priorErr
		}
		transfer = &captureTransfer{counts: counts, prior: prior}
	}
	work, carry, err := e.carryCheckout(ctx, key, listed, repo, &c, transfer)
	if err != nil {
		return nil, nil, err
	}
	if work.Head.ID != stage.Head {
		return nil, nil, errCaptureChanged
	}
	if transfer != nil && work.Staged != "" {
		// The preceding carry already transferred this index's objects.
		transfer.prior = append(transfer.prior, work.Staged)
	}
	lock := e.repoLock(ws)
	lock.RLock()
	defer lock.RUnlock()
	headTree, err := e.git(ctx, archive, "rev-parse", "--verify", stage.Head+"^{tree}")
	if err != nil {
		return nil, nil, err
	}
	// A capture before this one, when it is of the same files, already
	// put them here.
	digests, finished, err := finishedCaptures(archive, key)
	if err != nil && !errors.Is(err, errDamagedPartial) {
		return nil, nil, err
	}
	kept := false
	if transfer == nil {
		for _, earlier := range digests {
			pinned, pinErr := e.refTip(ctx, archive, capturePrefix(key)+earlier+captureTree)
			if pinErr != nil {
				return nil, nil, pinErr
			}
			kept = kept || pinned == stage.Tree
		}
	}
	var packed int64
	if stage.Tree != headTree && !kept {
		bound, boundErr := e.carryBound(ctx, repo, meta)
		if boundErr != nil {
			return nil, nil, boundErr
		}
		// A have that is a commit leaves none of its tree out of a pack
		// of a tree, so the have is HEAD's tree itself.
		if packed, err = e.saveBranchPack(ctx, key, meta, archive, []string{stage.Tree}, []string{headTree}, bound, false, transfer); err != nil {
			return nil, nil, err
		}
	}
	_, ref, err := publishRefs(key, meta)
	if err != nil {
		return nil, nil, err
	}
	tip, err := e.refTip(ctx, repo, ref)
	if err != nil {
		return nil, nil, err
	}
	m := captureManifest{Capture: c, Checkout: key, Checkouts: keys, Workspace: ws, Base: meta.Base, Head: work.Head, Tree: stage.Tree, Carry: carry.Digest, Ref: ref, Tip: tip, LeftOut: leftOut}
	if state != nil {
		m.State, m.Conversation = state.Point, state.Conversation
	}
	data, err := json.Marshal(m)
	if err != nil {
		return nil, nil, err
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if _, err = e.git(ctx, archive, "update-ref", capturePrefix(key)+digest+captureTree, stage.Tree); err != nil {
		return nil, nil, err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	if err = writeDurable(filepath.Join(dir, digest+".json"), data); err != nil {
		return nil, nil, err
	}
	if _, err = e.verifiedCapture(ctx, key, archive, digest); err != nil {
		return nil, nil, err
	}
	if err = e.syncUnder(archive, pinsPath(archive, capturePrefix(key)+digest), dir); err != nil {
		return nil, nil, err
	}
	if !c.Live {
		// The pack can take long. Processes that ran meanwhile leave no
		// proof.
		again, stageErr := e.stageCapture(ctx, key, meta)
		if stageErr != nil {
			return nil, nil, stageErr
		}
		if again != stage {
			return nil, nil, errCaptureChanged
		}
	}
	if state != nil {
		if err = state.Keep(statesOf(append(finished, m))...); err != nil {
			return nil, nil, err
		}
	}
	if len(leftOut) > 0 {
		if err = writeDurable(filepath.Join(dir, capturePartial), []byte(digest)); err != nil {
			return nil, nil, err
		}
	} else {
		// Both are on disk and verified. The carry goes first: between the
		// two the earlier capture is refused as stale, never published half
		// new.
		if err = writeDurable(filepath.Join(carryDir(archive, key), carryLatest), []byte(carry.Digest)); err != nil {
			return nil, nil, err
		}
		if err = writeDurable(filepath.Join(dir, carryLatest), []byte(digest)); err != nil {
			return nil, nil, err
		}
		if err = os.Remove(filepath.Join(dir, capturePartial)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
	}
	if err = e.dropUnfinished(ctx, archive, key); err != nil {
		return nil, nil, err
	}
	if state != nil {
		if _, finished, err = finishedCaptures(archive, key); err != nil {
			return nil, nil, err
		}
		if err = state.Keep(statesOf(finished)...); err != nil {
			return nil, nil, err
		}
	}
	carried, err := receiptDigest(carry.Digest)
	if err != nil {
		return nil, nil, err
	}
	proof := artifact.Receipt{Run: c.Run, Generation: c.Generation, Wake: c.Wake, Checkout: key, At: c.At, Clean: c.Clean}
	tree, held := proof, proof
	tree.Kind, tree.Manifest, tree.Size = "tree", artifact.Digest(sum), packed+int64(len(data))
	held.Kind, held.Manifest, held.Size = "carry", carried, carry.Size
	return []artifact.Receipt{tree, held}, leftOut, nil
}

// readCapture reads key's capture digest from archive when its bytes hash
// to the digest.
func readCapture(archive string, key domain.RunID, digest string) (m captureManifest, err error) {
	if _, err = receiptDigest(digest); err != nil {
		return m, fmt.Errorf("%w: %v", errInvalidCapture, err)
	}
	data, err := os.ReadFile(filepath.Join(captureDir(archive, key), digest+".json"))
	if err != nil {
		return m, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != digest {
		return m, fmt.Errorf("%w: its manifest does not hash to its digest", errInvalidCapture)
	}
	if err = json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%w: %v", errInvalidCapture, err)
	}
	if m.Checkout != key || !validObjectID(m.Tree) || !validObjectID(m.Head.ID) {
		return m, fmt.Errorf("%w: its manifest is not of checkout %s", errInvalidCapture, key)
	}
	return m, nil
}

// verifiedCapture reads key's capture digest from archive and returns it
// once a new reader, which borrows the archive alone, finds that the
// manifest is the one the digest names, that the archive pins its tree and
// holds every object of it, and that its carry is of the same capture and
// HEAD and verifies too.
func (e *Engine) verifiedCapture(ctx context.Context, key domain.RunID, archive, digest string) (captureManifest, error) {
	fail := func(err error) error {
		return fmt.Errorf("gitengine: verify the capture %s of session %s: %w", digest, key, err)
	}
	m, err := readCapture(archive, key, digest)
	if err != nil {
		return captureManifest{}, fail(err)
	}
	pinned, err := e.refTip(ctx, archive, capturePrefix(key)+digest+captureTree)
	if err != nil {
		return captureManifest{}, fail(err)
	}
	if pinned != m.Tree {
		return captureManifest{}, fail(fmt.Errorf("the archive does not hold tree %s under the capture", m.Tree))
	}
	work, err := e.verifiedCarry(ctx, key, archive, m.Carry)
	if err != nil {
		return captureManifest{}, fail(err)
	}
	if work.Capture == nil || !sameCapture(*work.Capture, m.Capture) || work.Head != m.Head || work.Base != m.Base {
		return captureManifest{}, fail(errors.New("its carry is of another capture"))
	}
	reader, err := e.archiveReader(ctx, key, archive)
	if err != nil {
		return captureManifest{}, fail(err)
	}
	defer func() { _ = os.RemoveAll(reader) }()
	if kind := e.objectType(ctx, reader, m.Tree); kind != "tree" {
		return captureManifest{}, fail(fmt.Errorf("%s is a %q, not a tree", m.Tree, kind))
	}
	if _, err = e.gitInput(ctx, reader, append(e.gitEnv(), "GIT_NO_REPLACE_OBJECTS=1"), []byte(m.Tree+"\n"), "rev-list", "--objects", "--quiet", "--stdin"); err != nil {
		return captureManifest{}, fail(err)
	}
	return m, nil
}

// captured is one checkout's proof as PublishCaptured validated it.
type captured struct {
	key           domain.RunID
	meta          runMeta
	repo, archive string
	digest        string
	m             captureManifest
}

// PublishCaptured releases what CaptureWork proved, with no sandbox: for
// each checkout of run it builds, from the stored tree, the commit a
// commit of the files would have made on the captured HEAD, signed with
// signingKey when one is given, and moves the session's branch to it only
// forward from the tip it reads. A branch that moved elsewhere or is gone
// is not written: the commit stays in the private archive, and the
// session's next checkout gets it as its carried HEAD. It returns the
// commit of run's own checkout, the same one however often it runs.
// receipts must be one tree and one carry proof of every checkout, all of
// one capture that is still each checkout's latest; otherwise nothing is
// built or published.
func (e *Engine) PublishCaptured(ctx context.Context, run *domain.Run, receipts []artifact.Receipt, message string, author domain.GitIdentity, signingKey []byte) (string, error) {
	fail := func(err error) (string, error) {
		return "", fmt.Errorf("gitengine: publish the capture of session %s: %w", run.ID, err)
	}
	checkouts, err := e.readCaptured(ctx, run, receipts)
	if err != nil {
		return fail(err)
	}
	var commits []string
	for _, c := range checkouts {
		commit, commitErr := e.capturedCommit(ctx, c, message, author, signingKey)
		if commitErr != nil {
			return fail(fmt.Errorf("checkout %s: %w", c.key, commitErr))
		}
		commits = append(commits, commit)
	}
	for i, c := range checkouts {
		if err = e.publishCapturedCommit(ctx, c, commits[i]); errors.Is(err, errBranchMoved) {
			if c.meta, err = e.readRunMeta(c.key); err == nil {
				err = e.publishCapturedCommit(ctx, c, commits[i])
			}
		}
		if err != nil {
			return fail(fmt.Errorf("checkout %s: %w", c.key, err))
		}
	}
	return commits[0], ctx.Err()
}

// VerifyCaptured rereads the saved checkout proofs without committing or
// moving a branch. A worker release needs this before each delivery.
func (e *Engine) VerifyCaptured(ctx context.Context, run *domain.Run, receipts []artifact.Receipt) error {
	_, err := e.readCaptured(ctx, run, receipts)
	return err
}

func (e *Engine) readCaptured(ctx context.Context, run *domain.Run, receipts []artifact.Receipt) ([]captured, error) {
	keys, workspaces, err := captureCheckouts(run)
	if err != nil {
		return nil, err
	}
	if len(receipts) != 2*len(keys) {
		return nil, errors.New("the proof does not hold one tree and one carry of each checkout")
	}
	proofs := make(map[domain.RunID]map[string]artifact.Receipt, len(keys))
	first := receipts[0]
	for _, r := range receipts {
		if r.Run != run.ID || r.Generation != run.VMGeneration || r.Wake == 0 || r.Generation != first.Generation || r.Wake != first.Wake || !r.At.Equal(first.At) || r.Clean != first.Clean {
			return nil, errors.New("a proof is not of the session's captured sandbox")
		}
		if _, known := workspaces[r.Checkout]; !known || r.Kind != "tree" && r.Kind != "carry" {
			return nil, fmt.Errorf("unexpected %q proof of checkout %q", r.Kind, r.Checkout)
		}
		if proofs[r.Checkout] == nil {
			proofs[r.Checkout] = make(map[string]artifact.Receipt, 2)
		}
		if _, dup := proofs[r.Checkout][r.Kind]; dup {
			return nil, fmt.Errorf("repeated %s proof of checkout %s", r.Kind, r.Checkout)
		}
		proofs[r.Checkout][r.Kind] = r
	}
	var checkouts []captured
	for _, key := range keys {
		if len(proofs[key]) != 2 {
			return nil, fmt.Errorf("incomplete proof of checkout %s", key)
		}
		c, loadErr := e.loadCaptured(ctx, key, workspaces[key], keys, proofs[key]["tree"], proofs[key]["carry"])
		if loadErr != nil {
			return nil, fmt.Errorf("checkout %s: %w", key, loadErr)
		}
		checkouts = append(checkouts, c)
	}
	return checkouts, ctx.Err()
}

// loadCaptured checks the stored manifests the two proofs of key name
// against the proofs, the session's inventory and what the archive now
// names as the checkout's latest.
func (e *Engine) loadCaptured(ctx context.Context, key domain.RunID, ws domain.WorkspaceID, keys []domain.RunID, tree, carry artifact.Receipt) (captured, error) {
	c := captured{key: key, digest: hex.EncodeToString(tree.Manifest[:])}
	var err error
	if c.meta, err = e.readRunMeta(key); err != nil {
		return c, err
	}
	if c.meta.Workspace != ws || c.meta.Spare {
		return c, errors.New("workspace or checkout changed")
	}
	if c.repo, err = e.existingRepoPath(ws); err != nil {
		return c, err
	}
	c.archive = savedRepo(c.repo, vmOf(key))
	for dir, digest := range map[string]string{captureDir(c.archive, key): c.digest, carryDir(c.archive, key): hex.EncodeToString(carry.Manifest[:])} {
		latest, readErr := os.ReadFile(filepath.Join(dir, carryLatest))
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return c, readErr
		}
		if strings.TrimSpace(string(latest)) != digest {
			return c, ErrCaptureStale
		}
	}
	if c.m, err = e.verifiedCapture(ctx, key, c.archive, c.digest); err != nil {
		return c, err
	}
	proved := artifact.Capture{Run: tree.Run, Generation: tree.Generation, Wake: tree.Wake, At: tree.At, Clean: tree.Clean}
	switch {
	case !sameCapture(c.m.Capture, proved):
		return c, errors.New("its manifest is of another capture")
	case !slices.Equal(c.m.Checkouts, keys) || c.m.Workspace != ws || c.m.Base != c.meta.Base:
		return c, errors.New("its manifest is of another inventory")
	case c.m.Carry != hex.EncodeToString(carry.Manifest[:]):
		return c, errors.New("its tree and carry proofs are of different captures")
	}
	return c, nil
}

// capturedCommit is the commit of c's tree on its captured HEAD, or that
// HEAD when the files were its own. The archive records it under the
// capture before anything is published, so a repeat builds no second one.
func (e *Engine) capturedCommit(ctx context.Context, c captured, message string, author domain.GitIdentity, signingKey []byte) (string, error) {
	ref := capturePrefix(c.key) + c.digest + captureCommit
	commit, err := e.refTip(ctx, c.archive, ref)
	if err != nil {
		return "", err
	}
	if commit == "" {
		headTree, treeErr := e.git(ctx, c.archive, "rev-parse", "--verify", c.m.Head.ID+"^{tree}")
		if treeErr != nil {
			return "", treeErr
		}
		if commit = c.m.Head.ID; headTree != c.m.Tree {
			if commit, _, err = e.commitTree(ctx, c.archive, c.m.Tree, []string{c.m.Head.ID}, message, author, "", signingKey); err != nil {
				return "", err
			}
		}
		if _, err = e.git(ctx, c.archive, "update-ref", ref, commit, zeroObjectID); err != nil {
			// A release that ran beside this one recorded its commit first.
			if commit, _ = e.refTip(ctx, c.archive, ref); commit == "" {
				return "", err
			}
		}
	}
	final := carryPrefix(c.key) + c.m.Carry + carryFinal
	if _, err = e.git(ctx, c.archive, "update-ref", final, commit); err != nil {
		return "", err
	}
	settled := []string{pinsPath(c.archive, ref), pinsPath(c.archive, final)}
	// The captured HEAD is in a pack; a commit made here is a loose object.
	if loose := filepath.Join(c.archive, "objects", commit[:2], commit[2:]); commit != c.m.Head.ID {
		settled = append(settled, loose)
	}
	return commit, e.syncUnder(c.archive, settled...)
}

// publishCapturedCommit moves c's branch from the tip its capture read to
// commit when that is a fast-forward, with the objects the workspace
// repository lacks. It leaves a branch in any other state as it is.
func (e *Engine) publishCapturedCommit(ctx context.Context, c captured, commit string) error {
	_, ref, err := publishRefs(c.key, c.meta)
	if err != nil {
		return err
	}
	tip, err := e.refTip(ctx, c.repo, c.m.Ref)
	if err != nil {
		return err
	}
	if ref != c.m.Ref || c.m.Tip == commit {
		return nil
	}
	if tip == commit {
		// A release that stopped after the move left the record to this one.
		return e.recordPublished(ctx, c, commit)
	}
	// Only the branch and tip the capture read are moved: a branch since
	// renamed, deleted, rewound or advanced is someone's later choice. The
	// archive borrows the workspace repository, so it holds both commits.
	if tip == "" || tip != c.m.Tip || !e.isAncestor(ctx, c.archive, tip, commit) {
		return nil
	}
	bound, err := e.workspaceBound(ctx, c.repo, defaultPublishBound)
	if err != nil {
		return err
	}
	after, err := e.publishReservedPack(ctx, c.key, c.meta, c.repo, c.archive, ref, commit, tip, bound, packFromCapture)
	if err != nil {
		// A branch that moved under the publish keeps its new tip.
		if now, tipErr := e.refTip(ctx, c.repo, ref); tipErr == nil && now != tip {
			if now == commit {
				return e.recordPublished(ctx, c, commit)
			}
			return nil
		}
		return err
	}
	e.forgetRefusal(c.key)
	if after != tip {
		e.publishBranch(ctx, c.key, tip, after)
	}
	if after != commit {
		return nil
	}
	return e.recordPublished(ctx, c, commit)
}

// recordPublished names commit, which c's workspace repository holds, as
// the tip c's session published, in the session's store: where a later
// publish and the session's next checkout read it. Only a store that
// borrows the repository can name the commit, as a VM's does; the store of
// a checkout on the server's disk reads that checkout until it is removed.
func (e *Engine) recordPublished(ctx context.Context, c captured, commit string) error {
	store, err := e.snapshotStorePath(c.key)
	if err != nil {
		return err
	}
	if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed == "" {
		return borrowErr
	}
	lock := e.snapshotLock(c.key)
	lock.Lock()
	defer lock.Unlock()
	if err = e.updateRefs(ctx, store, "", "update "+publishedTipRef+" "+commit, "delete "+publishingTipRef); err != nil {
		return fmt.Errorf("gitengine: record the tip session %s published: %w", c.key, err)
	}
	return nil
}

// FetchCaptured copies into run into's checkout, as ref, the commit a
// release recorded for receipt, the tree proof of a released session's
// checkout in workspace ws: from the session's branch while it holds the
// commit, else from the session's private archive. With no such commit it
// fails with ErrNoCapturedCommit and the reason.
func (e *Engine) FetchCaptured(ctx context.Context, ws domain.WorkspaceID, receipt artifact.Receipt, into domain.RunID, ref string) (string, error) {
	dst, err := e.readRunMeta(into)
	if err != nil {
		return "", err
	}
	if dst.Workspace != ws {
		return "", fmt.Errorf("gitengine: session %s is not in workspace %s", into, ws)
	}
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return "", err
	}
	key, digest := receipt.Checkout, hex.EncodeToString(receipt.Manifest[:])
	refuse := func(why string) (string, error) {
		return "", fmt.Errorf("%w: fetch checkout %q of session %s into session %s: %s", ErrNoCapturedCommit, key, receipt.Run, into, why)
	}
	if receipt.Kind != "tree" || key == "" || vmOf(key) != receipt.Run {
		return refuse("the receipt is not a tree proof of that session")
	}
	archive := savedRepo(repo, receipt.Run)
	if !isBareRepo(archive) {
		return refuse("the session has no private archive in this workspace")
	}
	commit, err := e.refTip(ctx, archive, capturePrefix(key)+digest+captureCommit)
	if err != nil {
		return "", err
	}
	if commit == "" {
		return refuse("no release recorded a commit for the receipt")
	}
	source := archive
	if held, _ := e.git(ctx, repo, "--no-replace-objects", "for-each-ref", "--count=1", "--format=%(refname)", "--contains", commit, "refs/heads/"); held != "" {
		source = repo
	} else {
		m, readErr := readCapture(archive, key, digest)
		if readErr != nil {
			return refuse(readErr.Error())
		}
		walk := commit + "\n"
		if validObjectID(m.Base) {
			walk += "^" + m.Base + "\n"
		}
		if _, err = e.gitInput(ctx, archive, append(e.gitEnv(), "GIT_NO_REPLACE_OBJECTS=1"), []byte(walk), "rev-list", "--objects", "--quiet", "--stdin"); err != nil {
			return refuse("no branch of the workspace holds " + commit + ", and the archive no longer holds all of it: " + err.Error())
		}
	}
	return e.fetchCommit(ctx, repo, source, commit, commit, into, dst, ref)
}
