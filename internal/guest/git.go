package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// MaxDiffEventBytes bounds one run.diff payload the git service sends.
	MaxDiffEventBytes = 16 << 20
	// MaxPatchBytes bounds a rendered patch, as the server's own.
	MaxPatchBytes = 64 << 20
	// ObjectsChunk is how much of a pack one Objects message carries.
	ObjectsChunk = 256 << 10
	// MaxFileBytes bounds a file the Files view reads or writes, as the
	// server's own.
	MaxFileBytes = 64 << 20
	// maxTreeReply bounds one directory listing.
	maxTreeReply = 16 << 20
)

// GitReason names a failure of the server's git engine across the API, so
// the server can tell it apart from a broken call.
type GitReason string

const (
	ReasonSnapshotTreeMissing  GitReason = "snapshot-tree-missing"
	ReasonInvalidObjectID      GitReason = "invalid-object-id"
	ReasonSnapshotStorageLimit GitReason = "snapshot-storage-limit"
	ReasonEvidenceStorageLimit GitReason = "evidence-storage-limit"
	ReasonCheckoutNotFound     GitReason = "checkout-not-found"
	ReasonInvalidPath          GitReason = "invalid-path"
	ReasonRevisionConflict     GitReason = "revision-conflict"
	ReasonFileNotFound         GitReason = "file-not-found"
	ReasonPathExists           GitReason = "path-exists"
	ReasonPathNotFound         GitReason = "path-not-found"
	ReasonInvalidQuery         GitReason = "invalid-query"
	ReasonSearchTimeout        GitReason = "search-timeout"
)

// GitError is a git service call that failed for Reason.
type GitError struct {
	Reason  GitReason
	Message string
}

func (e *GitError) Error() string { return e.Message }

// PackTooLargeError is a pack longer than Limit: Size bytes in all, or at
// least Size when the stream ended before the pack did.
type PackTooLargeError struct {
	Limit, Size int64
	Whole       bool
}

func (e *PackTooLargeError) Error() string {
	size := fmt.Sprintf("%d bytes", e.Size)
	if !e.Whole {
		size = "at least " + size
	}
	return fmt.Sprintf("%v: %s, over %d bytes", ErrPackTooLarge, size, e.Limit)
}

func (e *PackTooLargeError) Unwrap() error { return ErrPackTooLarge }

var (
	// ErrPackTooLarge reports a pack longer than the caller's limit.
	ErrPackTooLarge = errors.New("guest: pack exceeds its size limit")
	// ErrVMNotRunning reports a VM known not to run, whose git service no
	// call can reach.
	ErrVMNotRunning = errors.New("guest: the VM is not running")
)

// Git is the client of one VM's git service.
type Git struct {
	conn *grpc.ClientConn
	api  guestpb.GitClient
}

// DialGit returns a client of the git service behind vsockPath, which
// connects and reconnects as Dial's does.
func DialGit(vsockPath string) (*Git, error) {
	return NewGit(vsockDialer(vsockPath, GitPort))
}

// NewGit returns a client of the git service over the connections dial
// opens, as NewClient does for the helper.
func NewGit(dial Dialer) (*Git, error) {
	conn, err := dialWith(dial)
	if err != nil {
		return nil, err
	}
	return &Git{conn: conn, api: guestpb.NewGitClient(conn)}, nil
}

// Close closes the connection.
func (g *Git) Close() error { return g.conn.Close() }

// Checkout is the identity of a checkout the configuration mounted under
// Key: on its first boot it gets Branch at Base, and Origin as its origin
// remote when set. UID and GID are the session user, who must own its
// files. Spare marks a spare session's checkout, whose first boot also
// refreshes its index for the Switch of a claim. A Head other than "" is
// where the first boot puts Branch in place of the commit the disk was cut
// at; Base stays the fork point.
type Checkout struct {
	Key        string
	Workspace  string
	Branch     string
	Base       string
	BaseBranch string
	Origin     string
	UID, GID   int
	Spare      bool
	Head       string
	// Settings and Exclude are the .git/config and .git/info/exclude the
	// boot puts in place after a confined sandbox
	// (gitengine.ResetCarriedGit), or "". A VM's record never keeps them.
	Settings string `json:"-"`
	Exclude  string `json:"-"`
	// ResetToken is the token of that reset (gitengine.FreshSettings).
	ResetToken string `json:"-"`
	// ResetAgent is the harness of the session's agent, which decides what
	// that reset sets aside (gitengine.FreshSettings).
	ResetAgent string `json:"-"`
	// Ignored are the ignored paths the checkout was kept for, joined by
	// NULs: the helper has them outside the session's reach while its setup
	// script runs.
	Ignored string `json:"-"`
}

// Reset is what the reset of a checkout's git directory removed, by key
// or path, and the sentences it adds, such as where it moved something.
type Reset struct {
	Removed, Notes []string
}

// Setup sets up the checkouts, which must come before the session's first
// process: each gets its run branch on its first boot and its diff watch.
// It returns, by checkout key, the reset of each checkout given Settings;
// a checkout given Settings that the helper did not reset is an error.
func (g *Git) Setup(ctx context.Context, checkouts []Checkout) (map[string]Reset, error) {
	req := &guestpb.SetupRequest{}
	for _, c := range checkouts {
		req.Checkouts = append(req.Checkouts, &guestpb.Checkout{
			Key: c.Key, Workspace: c.Workspace, Branch: c.Branch, Base: c.Base, BaseBranch: c.BaseBranch, Origin: c.Origin,
			Uid: uint32(c.UID), Gid: uint32(c.GID), Spare: c.Spare, Head: c.Head, Settings: []byte(c.Settings), Exclude: []byte(c.Exclude), ResetToken: c.ResetToken, ResetAgent: c.ResetAgent,
			Ignored: strings.FieldsFunc(c.Ignored, func(r rune) bool { return r == 0 }),
		})
	}
	reply, err := retry(ctx, func() (*guestpb.SetupReply, error) { return g.api.Setup(ctx, req) })
	if err != nil {
		return nil, fmt.Errorf("guest: set up checkouts: %w", err)
	}
	for _, c := range checkouts {
		if c.Ignored != "" && !reply.GetIgnoredAside() {
			return nil, errors.New("guest: set up checkouts: this session's VM runs a helper older than the Cloudfield server, which cannot keep the setup script from the ignored files its checkout holds")
		}
	}
	resets := map[string]Reset{}
	for _, r := range reply.GetResets() {
		resets[r.GetKey()] = Reset{Removed: append([]string{}, r.GetRemoved()...), Notes: append([]string{}, r.GetNotes()...)}
	}
	for _, c := range checkouts {
		if _, ok := resets[c.Key]; c.Settings != "" && !ok {
			return nil, fmt.Errorf("guest: set up checkouts: the VM's helper did not reset the git settings of checkout %s", c.Key)
		}
	}
	return resets, nil
}

// WatchEvent is one event of a checkout's diff watch. Exactly one of Diff,
// Head, Held and Changed is set; Seq is nonzero for all but Changed, which
// needs no acknowledgement. Held asks which of its blob ids the workspace
// repository lacks, HeldStart marking a count's first question; Answer
// acknowledges it.
type WatchEvent struct {
	Seq       uint64
	Diff      []byte
	Head      string
	Held      []string
	HeldStart bool
	Changed   bool
}

// Watch is one checkout's open diff watch.
type Watch struct {
	stream grpc.BidiStreamingClient[guestpb.WatchAck, guestpb.WatchEvent]
}

// Watch opens the diff watch of the checkout named key, replacing any
// other watch of it. It lasts until ctx ends or the connection breaks.
func (g *Git) Watch(ctx context.Context, key string) (*Watch, error) {
	stream, err := g.api.Watch(ctx, grpc.MaxCallRecvMsgSize(MaxDiffEventBytes+4<<10))
	if err != nil {
		return nil, fmt.Errorf("guest: watch %s: %w", key, err)
	}
	if err := stream.Send(&guestpb.WatchAck{Key: key, Counts: true}); err != nil {
		return nil, fmt.Errorf("guest: watch %s: %w", key, err)
	}
	return &Watch{stream: stream}, nil
}

// Next waits for the next event.
func (w *Watch) Next() (WatchEvent, error) {
	ev, err := w.stream.Recv()
	if err != nil {
		return WatchEvent{}, err
	}
	out := WatchEvent{Seq: ev.GetSeq()}
	switch kind := ev.GetKind().(type) {
	case *guestpb.WatchEvent_Diff:
		out.Diff = kind.Diff
	case *guestpb.WatchEvent_Head:
		out.Head = truncate(kind.Head)
	case *guestpb.WatchEvent_Changed:
		out.Changed = true
	case *guestpb.WatchEvent_Held:
		out.Held, out.HeldStart = kind.Held.GetIds(), kind.Held.GetStart()
		if len(out.Held) == 0 || len(out.Held) > MaxHeldQuery {
			return WatchEvent{}, fmt.Errorf("guest: watch asked about %d blobs at once, not 1 to %d", len(out.Held), MaxHeldQuery)
		}
	default:
		return WatchEvent{}, errors.New("guest: watch event of unknown kind")
	}
	if (out.Seq == 0) != out.Changed {
		return WatchEvent{}, errors.New("guest: watch event with a sequence number that does not match its kind")
	}
	return out, nil
}

// Ack acknowledges event seq; a non-nil failure refuses it, for reason
// when the server has a name for it.
func (w *Watch) Ack(seq uint64, failure error, reason GitReason) error {
	ack := &guestpb.WatchAck{Seq: seq}
	if failure != nil {
		ack.Error, ack.Reason = truncate(failure.Error()), string(reason)
	}
	return w.stream.Send(ack)
}

// Answer acknowledges held event seq with the ids the workspace repository
// lacks.
func (w *Watch) Answer(seq uint64, missing []string) error {
	return w.stream.Send(&guestpb.WatchAck{Seq: seq, Missing: missing})
}

// Flush takes the checkout's last snapshot, returns once its Watch
// delivered it, and stops the checkout's diff watch until the next Watch.
func (g *Git) Flush(ctx context.Context, key string) error {
	if _, err := g.api.Flush(ctx, &guestpb.FlushRequest{Key: key}); err != nil {
		return gitErr("flush", key, err)
	}
	return nil
}

// SnapshotNow takes a snapshot of the changes the checkout's diff watch has
// seen and returns once its Watch delivered it. A helper from before the
// call answers Unimplemented.
func (g *Git) SnapshotNow(ctx context.Context, key string) error {
	if _, err := g.api.SnapshotNow(ctx, &guestpb.SnapshotNowRequest{Key: key}); err != nil {
		return gitErr("snapshot now", key, err)
	}
	return nil
}

// Objects writes to w a pack of every object reachable from wants and from
// none of haves. Past limit bytes it writes no more, reads the rest of the
// pack to count it until ctx ends, and fails with a *PackTooLargeError.
func (g *Git) Objects(ctx context.Context, key string, wants, haves []string, w io.Writer, limit int64) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := g.api.Objects(ctx, &guestpb.ObjectsRequest{Key: key, Wants: wants, Haves: haves})
	if err != nil {
		return gitErr("objects", key, err)
	}
	var written int64
	for {
		chunk, err := stream.Recv()
		switch {
		case written > limit:
			if err == nil {
				written += int64(len(chunk.GetData()))
				continue
			}
			return fmt.Errorf("guest: objects %s: %w", key, &PackTooLargeError{Limit: limit, Size: written, Whole: errors.Is(err, io.EOF)})
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return gitErr("objects", key, err)
		}
		data := chunk.GetData()
		if written += int64(len(data)); written > limit {
			continue
		}
		if _, err := w.Write(data); err != nil {
			return fmt.Errorf("guest: objects %s: %w", key, err)
		}
	}
}

// Head returns the commit the checkout's HEAD names.
func (g *Git) Head(ctx context.Context, key string) (string, error) {
	reply, err := g.api.Head(ctx, &guestpb.HeadRequest{Key: key})
	if err != nil {
		return "", gitErr("head", key, err)
	}
	return truncate(reply.GetCommit()), nil
}

// RefreshObjects brings the checked copy of the checkout's objects, which
// Objects packs from, up to date with what the checkout holds now, whatever
// its HEAD names. A guest older than the call answers
// ErrGuestRefreshOutdated.
func (g *Git) RefreshObjects(ctx context.Context, key string) error {
	_, err := g.api.RefreshObjects(ctx, &guestpb.RefreshObjectsRequest{Key: key})
	return newerCallErr("refresh objects", key, err, ErrGuestRefreshOutdated)
}

// Cut makes the tree StartHelper recorded for helper under key: a linked
// worktree at the recorded commit on the recorded branch, which the
// checkout it is cut from gets at that commit.
func (g *Git) Cut(ctx context.Context, helper HelperRef, key string) error {
	if _, err := g.api.Cut(ctx, &guestpb.CutRequest{Key: key, Helper: helper.proto()}); err != nil {
		return gitErr("cut", key, err)
	}
	return nil
}

// Parked is what Park left in the checkout a tree was cut from. Head is the
// commit of the tree's branch there: on the checkout's copy of the branch
// or, when the checkout had moved or removed that copy, under the ref Kept,
// which is this life of the helper's alone. Dropped is a park with discard
// whose checkout could take neither objects nor a ref: Head is empty.
type Parked struct {
	Head, Kept string
	Dropped    bool
}

// Park publishes the branch of quiesced helper's tree key into the checkout
// it was cut from. It refuses a tree with uncommitted files unless discard
// is set, and a checkout that cannot take the branch unless discard is set.
func (g *Git) Park(ctx context.Context, helper HelperRef, key string, discard bool) (Parked, error) {
	reply, err := g.api.Park(ctx, &guestpb.ParkRequest{Key: key, Discard: discard, Helper: helper.proto()})
	if err != nil {
		return Parked{}, gitErr("park", key, err)
	}
	return Parked{Head: truncate(reply.GetHead()), Kept: truncate(reply.GetKept()), Dropped: reply.GetDropped()}, nil
}

// Observe reads the checkout now: the commit HEAD names, and whether its
// files are exactly that commit's. A guest older than the call answers
// ErrGuestObserveOutdated.
func (g *Git) Observe(ctx context.Context, key string) (head string, clean bool, err error) {
	reply, err := g.api.Observe(ctx, &guestpb.ObserveRequest{Key: key})
	if err != nil {
		return "", false, newerCallErr("observe", key, err, ErrGuestObserveOutdated)
	}
	return truncate(reply.GetHead()), reply.GetClean(), nil
}

// Patch is a rendered diff of a checkout, untrusted as everything the VM
// sends.
type Patch struct {
	Base      string
	Text      string
	Truncated bool
	ForkTree  string
}

// Patch renders the checkout's live diff from the snapshot tree from, or
// from its effective base when from is empty, within the snapshot bound,
// which counts every blob. It is the call a guest older than Counted
// answers.
func (g *Git) Patch(ctx context.Context, key, from string, maxBytes int) (Patch, error) {
	maxBytes = min(max(maxBytes, 0), MaxPatchBytes)
	reply, err := g.api.Patch(ctx, &guestpb.PatchRequest{Key: key, From: from, MaxBytes: uint32(maxBytes)},
		grpc.MaxCallRecvMsgSize(MaxPatchBytes+64<<10))
	if err != nil {
		return Patch{}, gitErr("patch", key, err)
	}
	return checkedPatch("patch", key, reply, maxBytes)
}

// CountedPatch is Patch whose snapshot bound counts only the blobs held
// says the workspace repository lacks.
func (g *Git) CountedPatch(ctx context.Context, key, from string, maxBytes int, held Held) (Patch, error) {
	maxBytes = min(max(maxBytes, 0), MaxPatchBytes)
	call := &guestpb.CountedCall{Call: &guestpb.CountedCall_Patch{Patch: &guestpb.PatchRequest{Key: key, From: from, MaxBytes: uint32(maxBytes)}}}
	reply, err := g.countedPatch(ctx, "patch", key, call, held)
	if err != nil {
		return Patch{}, err
	}
	return checkedPatch("patch", key, reply, maxBytes)
}

func checkedPatch(op, key string, reply *guestpb.PatchReply, maxBytes int) (Patch, error) {
	if maxBytes > 0 && len(reply.GetText()) > maxBytes {
		return Patch{}, fmt.Errorf("guest: %s %s: helper sent %d bytes for a %d-byte limit", op, key, len(reply.GetText()), maxBytes)
	}
	return Patch{Base: truncate(reply.GetBase()), Text: reply.GetText(), Truncated: reply.GetTruncated(), ForkTree: truncate(reply.GetForkTree())}, nil
}

// Stage writes a tree of the whole checkout and returns it with the commit
// HEAD names: for the server's final commit, or for evidence within the
// evidence bound, which then counts every blob.
func (g *Git) Stage(ctx context.Context, key string, evidence bool) (tree, head string, err error) {
	purpose := guestpb.StageRequest_PURPOSE_COMMIT
	if evidence {
		purpose = guestpb.StageRequest_PURPOSE_EVIDENCE
	}
	reply, err := g.api.Stage(ctx, &guestpb.StageRequest{Key: key, Purpose: purpose})
	if err != nil {
		return "", "", gitErr("stage", key, err)
	}
	return truncate(reply.GetTree()), truncate(reply.GetHead()), nil
}

// CommitStage is what StageCommit returns: Tree and Head as Stage does, and
// Index, the tree of the checkout's index as it stood before the stage.
// When git could not write one, as for an index with conflicts, Index is
// empty and IndexError is git's reason. A guest from before the field
// leaves both empty.
type CommitStage struct{ Tree, Head, Index, IndexError string }

// StageCommit is Stage for the server's final commit.
func (g *Git) StageCommit(ctx context.Context, key string) (CommitStage, error) {
	reply, err := g.api.Stage(ctx, &guestpb.StageRequest{Key: key, Purpose: guestpb.StageRequest_PURPOSE_COMMIT})
	if err != nil {
		return CommitStage{}, gitErr("stage", key, err)
	}
	return CommitStage{
		Tree: truncate(reply.GetTree()), Head: truncate(reply.GetHead()),
		Index: truncate(reply.GetStaged()), IndexError: truncate(reply.GetStagedError()),
	}, nil
}

// StageEvidence writes a tree of the whole checkout within the evidence
// bound, which counts only the blobs held says the workspace repository
// lacks, and returns it with the commit HEAD names.
func (g *Git) StageEvidence(ctx context.Context, key string, held Held) (tree, head string, err error) {
	call := &guestpb.CountedCall{Call: &guestpb.CountedCall_Stage{Stage: &guestpb.StageRequest{Key: key, Purpose: guestpb.StageRequest_PURPOSE_EVIDENCE}}}
	var reply *guestpb.StageReply
	err = g.counted(ctx, "stage", key, call, held, func(out *guestpb.CountedOut) (bool, error) {
		if reply = out.GetStage(); reply == nil {
			return false, fmt.Errorf("guest: stage %s: helper sent %T, not a tree", key, out.GetKind())
		}
		return true, nil
	})
	if err != nil {
		return "", "", err
	}
	if reply == nil {
		return "", "", fmt.Errorf("guest: stage %s: the call ended without a tree", key)
	}
	return truncate(reply.GetTree()), truncate(reply.GetHead()), nil
}

// CountedObjects is Objects for a snapshot or evidence tree: the pack holds
// of the blobs only those held says the workspace repository lacks.
func (g *Git) CountedObjects(ctx context.Context, key string, wants, haves []string, held Held, w io.Writer, limit int64) error {
	call := &guestpb.CountedCall{Call: &guestpb.CountedCall_Objects{Objects: &guestpb.ObjectsRequest{Key: key, Wants: wants, Haves: haves}}}
	var written int64
	return g.counted(ctx, "objects", key, call, held, func(out *guestpb.CountedOut) (bool, error) {
		data := out.GetChunk().GetData()
		if len(data) == 0 {
			return false, fmt.Errorf("guest: objects %s: helper sent %T, not pack bytes", key, out.GetKind())
		}
		if written += int64(len(data)); written > limit {
			return false, fmt.Errorf("guest: objects %s: %w (%d bytes)", key, ErrPackTooLarge, limit)
		}
		if _, err := w.Write(data); err != nil {
			return false, fmt.Errorf("guest: objects %s: %w", key, err)
		}
		return false, nil
	})
}

// RefUpdate moves Ref to New, only from Old when Old is set.
type RefUpdate struct {
	Ref, New, Old string
}

// Install adds pack's objects to the checkout, synced to disk, and applies
// updates with reflogMessage. A non-empty index makes the index Stage wrote
// for a commit the checkout's, when its tree is index.
func (g *Git) Install(ctx context.Context, key string, updates []RefUpdate, reflogMessage, index string, pack io.Reader) error {
	first := &guestpb.InstallChunk{Key: key, ReflogMessage: reflogMessage, Index: index}
	for _, u := range updates {
		first.Updates = append(first.Updates, &guestpb.RefUpdate{Ref: u.Ref, New: u.New, Old: u.Old})
	}
	return g.install(ctx, first, pack)
}

// Stash is one stash for InstallCarried to store: its commit and message.
type Stash struct{ Commit, Message string }

// InstallCarried is Install that also stores stashes, oldest first, as git
// stash store does, after the updates.
func (g *Git) InstallCarried(ctx context.Context, key string, updates []RefUpdate, stashes []Stash, reflogMessage string, pack io.Reader) error {
	first := &guestpb.InstallChunk{Key: key, ReflogMessage: reflogMessage}
	for _, u := range updates {
		first.Updates = append(first.Updates, &guestpb.RefUpdate{Ref: u.Ref, New: u.New, Old: u.Old})
	}
	for _, s := range stashes {
		first.Stashes = append(first.Stashes, &guestpb.Stash{Commit: s.Commit, Message: s.Message})
	}
	return g.install(ctx, first, pack)
}

// InstallUnsynced adds pack's objects to the checkout without syncing a
// small pack's to disk. It is for the Switch of a spare's claim, whose own
// writes to the files, the index and the refs are not synced either. The
// session is a person's from then on, and a VM that stops without a clean
// shutdown before those writes reach the disk can keep refs that name
// missing or empty objects. The helper bounds that: it syncs the checkout's
// filesystem as soon as Switch is done, without holding its reply.
func (g *Git) InstallUnsynced(ctx context.Context, key string, pack io.Reader) error {
	return g.install(ctx, &guestpb.InstallChunk{Key: key, Unsynced: true}, pack)
}

func (g *Git) install(ctx context.Context, first *guestpb.InstallChunk, pack io.Reader) error {
	key := first.GetKey()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := g.api.Install(ctx)
	if err != nil {
		return gitErr("install", key, err)
	}
	buf := make([]byte, ObjectsChunk)
	chunk := first
	for {
		n, readErr := io.ReadFull(pack, buf)
		chunk.Data = buf[:n]
		// A failed send means the call ended; its status comes below.
		if err := stream.Send(chunk); err != nil {
			break
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
		if readErr != nil {
			return fmt.Errorf("guest: install %s: %w", key, readErr)
		}
		chunk = &guestpb.InstallChunk{}
	}
	if _, err := stream.CloseAndRecv(); err != nil {
		return gitErr("install", key, err)
	}
	return nil
}

// Switch moves the checkout c names, which nothing has written to since it
// was set up at the commit from, to c.Base, a commit Install brought, and
// starts its identity, snapshot store and diff watch again from there. It
// returns the helper's own steps; a helper from before it timed them
// returns none.
func (g *Git) Switch(ctx context.Context, c Checkout, from string) ([]Step, error) {
	reply, err := g.api.Switch(ctx, &guestpb.SwitchRequest{From: from, Checkout: &guestpb.Checkout{
		Key: c.Key, Workspace: c.Workspace, Branch: c.Branch, Base: c.Base, BaseBranch: c.BaseBranch, Origin: c.Origin,
		Uid: uint32(c.UID), Gid: uint32(c.GID),
	}})
	if err != nil {
		return nil, gitErr("switch", c.Key, err)
	}
	return steps(reply.GetSteps()), nil
}

// TreeEntry is one child of a checkout directory.
type TreeEntry struct {
	Name string
	Kind string
	Size int64
}

// Tree lists the children of dir in the checkout.
func (g *Git) Tree(ctx context.Context, key, dir string) ([]TreeEntry, error) {
	reply, err := g.api.Tree(ctx, &guestpb.TreeRequest{Key: key, Dir: dir}, grpc.MaxCallRecvMsgSize(maxTreeReply))
	if err != nil {
		return nil, gitErr("tree", key, err)
	}
	out := make([]TreeEntry, len(reply.GetEntries()))
	for i, e := range reply.GetEntries() {
		out[i] = TreeEntry{Name: truncate(e.GetName()), Kind: truncate(e.GetKind()), Size: e.GetSize()}
	}
	return out, nil
}

// ReadFile reads at most maxBytes of path in the checkout, and reports
// whether it read all of the file and how large the file is.
func (g *Git) ReadFile(ctx context.Context, key, path string, maxBytes int) ([]byte, bool, int64, error) {
	maxBytes = min(max(maxBytes, 1), MaxFileBytes)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := g.api.ReadFile(ctx, &guestpb.ReadFileRequest{Key: key, Path: path, MaxBytes: uint32(maxBytes)})
	if err != nil {
		return nil, false, 0, gitErr("read", key, err)
	}
	var content []byte
	size := int64(-1)
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, 0, gitErr("read", key, err)
		}
		if size < 0 {
			size = chunk.GetSize()
		}
		if len(content)+len(chunk.GetData()) > maxBytes {
			return nil, false, 0, fmt.Errorf("guest: read %s: helper sent more than the %d-byte limit", key, maxBytes)
		}
		content = append(content, chunk.GetData()...)
	}
	if size < int64(len(content)) {
		return nil, false, 0, fmt.Errorf("guest: read %s: helper sent %d bytes of a %d-byte file", key, len(content), size)
	}
	return content, size > int64(len(content)), size, nil
}

// WriteFile writes content to path in the checkout, when revision is empty
// or the file's current one.
func (g *Git) WriteFile(ctx context.Context, key, path string, content []byte, revision string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := g.api.WriteFile(ctx)
	if err != nil {
		return gitErr("write", key, err)
	}
	chunk := &guestpb.WriteFileChunk{Key: key, Path: path, Revision: revision}
	for {
		n := min(len(content), ObjectsChunk)
		chunk.Data, content = content[:n], content[n:]
		// A failed send means the call ended; its status comes below.
		if stream.Send(chunk) != nil || len(content) == 0 {
			break
		}
		chunk = &guestpb.WriteFileChunk{}
	}
	if _, err = stream.CloseAndRecv(); err != nil {
		return gitErr("write", key, err)
	}
	return nil
}

// RenamePath moves from to to in the checkout, as the server's FilesRename
// does for a checkout on its own disk.
func (g *Git) RenamePath(ctx context.Context, key, from, to string) error {
	_, err := g.api.RenamePath(ctx, &guestpb.RenamePathRequest{Key: key, From: from, To: to})
	return newerCallErr("rename", key, err, ErrGuestPathsOutdated)
}

// RemovePath deletes path, with everything in it, from the checkout.
func (g *Git) RemovePath(ctx context.Context, key, path string) error {
	_, err := g.api.RemovePath(ctx, &guestpb.RemovePathRequest{Key: key, Path: path})
	return newerCallErr("remove", key, err, ErrGuestPathsOutdated)
}

// SearchMatch is one line Search found, untrusted as everything the VM
// sends.
type SearchMatch struct {
	Path       string
	Line       int64
	Text       string
	MatchStart int64
	MatchEnd   int64
}

// Find lists every file of the checkout, as the server's FilesFind does for
// a checkout on its own disk, and reports whether there were more.
func (g *Git) Find(ctx context.Context, key string) ([]string, bool, error) {
	reply, err := g.api.Find(ctx, &guestpb.FindRequest{Key: key}, grpc.MaxCallRecvMsgSize(maxTreeReply))
	if err != nil {
		return nil, false, newerCallErr("find", key, err, ErrGuestSearchOutdated)
	}
	return reply.GetPaths(), reply.GetTruncated(), nil
}

// Search finds the lines of the checkout's files that hold query, as the
// server's FilesSearch does, and reports whether there were more.
func (g *Git) Search(ctx context.Context, key, query string, regex, caseSensitive bool) ([]SearchMatch, bool, error) {
	req := &guestpb.SearchRequest{Key: key, Query: query, Regex: regex, CaseSensitive: caseSensitive}
	reply, err := g.api.Search(ctx, req, grpc.MaxCallRecvMsgSize(maxTreeReply))
	if err != nil {
		return nil, false, newerCallErr("search", key, err, ErrGuestSearchOutdated)
	}
	out := make([]SearchMatch, len(reply.GetMatches()))
	for i, m := range reply.GetMatches() {
		out[i] = SearchMatch{Path: m.GetPath(), Line: m.GetLine(), Text: m.GetText(), MatchStart: m.GetMatchStart(), MatchEnd: m.GetMatchEnd()}
	}
	return out, reply.GetTruncated(), nil
}

// UncarriedWork is something a checkout holds that a commit of it cannot
// carry: its Kind, its Name and the Commit it holds, if any. What a VM
// sends is untrusted.
type UncarriedWork struct{ Kind, Name, Commit string }

// Uncarried lists what the checkout holds that a commit of it cannot carry.
func (g *Git) Uncarried(ctx context.Context, key string) ([]UncarriedWork, error) {
	return g.uncarried(ctx, &guestpb.UncarriedRequest{Key: key})
}

// Unsaved is Uncarried with what a checkout that goes with no commit made of
// it would lose too. A guest that does not say it looked answers
// ErrGuestCheckOutdated.
func (g *Git) Unsaved(ctx context.Context, key string) ([]UncarriedWork, error) {
	return g.uncarried(ctx, &guestpb.UncarriedRequest{Key: key, Unsaved: true})
}

func (g *Git) uncarried(ctx context.Context, req *guestpb.UncarriedRequest) ([]UncarriedWork, error) {
	key := req.GetKey()
	reply, err := g.api.Uncarried(ctx, req)
	// A call cut at its deadline ends as either side saw it first: the
	// caller reads both as the deadline.
	if status.Code(err) == codes.DeadlineExceeded || err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("guest: uncarried %s: %w: %v", key, context.DeadlineExceeded, err)
	}
	if err != nil {
		return nil, newerCallErr("uncarried", key, err, ErrGuestCheckOutdated)
	}
	if req.GetUnsaved() && !reply.GetUnsaved() {
		return nil, fmt.Errorf("guest: uncarried %s: %w", key, ErrGuestCheckOutdated)
	}
	out := make([]UncarriedWork, len(reply.GetWork()))
	for i, w := range reply.GetWork() {
		out[i] = UncarriedWork{Kind: truncate(w.GetKind()), Name: truncate(w.GetName()), Commit: truncate(w.GetCommit())}
	}
	return out, nil
}

// CarriedRef is one name a checkout gave an object.
type CarriedRef struct{ Name, ID string }

// CarryListing is the git work of a checkout that a commit of its files
// does not hold. Refs are named below refs/, without the stash, the
// remote-tracking refs of origin and refs/aether/. Stashes are newest
// first. Worktrees are named by their records, and Operations by the file
// that holds each commit. What a VM sends is untrusted.
type CarryListing struct {
	HeadRef, Head               string
	Refs, Worktrees, Operations []CarriedRef
	Stashes                     []string
	// Staged is, by linked worktree, the tree of its own index when the
	// worktree's entry, a commit made of its files, holds another.
	Staged []CarriedRef
}

// Carry lists the checkout's git work that a commit does not hold, read in
// parts and refused over MaxCarryListingBytes. A guest from before the call
// answers ErrGuestCheckOutdated.
func (g *Git) Carry(ctx context.Context, key string) (CarryListing, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := g.api.Carry(ctx, &guestpb.CarryRequest{Key: key})
	if err != nil {
		return CarryListing{}, newerCallErr("carry", key, err, ErrGuestCheckOutdated)
	}
	var l CarryListing
	size := 0
	add := func(to *[]CarriedRef, in []*guestpb.CarriedRef) {
		for _, r := range in {
			size += len(r.GetName()) + len(r.GetId())
			*to = append(*to, CarriedRef{Name: r.GetName(), ID: r.GetId()})
		}
	}
	for first := true; ; first = false {
		reply, recvErr := stream.Recv()
		if errors.Is(recvErr, io.EOF) {
			return l, nil
		}
		if recvErr != nil {
			return CarryListing{}, newerCallErr("carry", key, recvErr, ErrGuestCheckOutdated)
		}
		if first {
			l.HeadRef, l.Head = reply.GetHeadRef(), reply.GetHead()
		}
		add(&l.Refs, reply.GetRefs())
		add(&l.Worktrees, reply.GetWorktrees())
		add(&l.Operations, reply.GetOperations())
		add(&l.Staged, reply.GetStaged())
		for _, id := range reply.GetStashes() {
			size += len(id)
			l.Stashes = append(l.Stashes, id)
		}
		if size > MaxCarryListingBytes {
			return CarryListing{}, fmt.Errorf("guest: carry %s: the checkout lists more than %d bytes of names", key, MaxCarryListingBytes)
		}
	}
}

// MaxCarryListingBytes bounds the names and ids of one checkout's listing.
const MaxCarryListingBytes = 32 << 20

// ErrGuestCheckOutdated reports a VM whose guest predates Uncarried.
var ErrGuestCheckOutdated = errors.New("this session's VM runs a guest older than the Cloudfield server, which cannot look for work a commit cannot carry, such as a stash or another branch")

// ErrGuestObserveOutdated reports a VM whose guest predates Observe.
var ErrGuestObserveOutdated = errors.New("this session's VM runs a guest older than the Cloudfield server, which cannot read the checkout's state")

// ErrGuestRefreshOutdated reports a VM whose guest predates RefreshObjects.
var ErrGuestRefreshOutdated = errors.New("this session's VM runs a guest older than the Cloudfield server, which brings its copy of the checkout's objects up to date only on a read of HEAD")

// ErrGuestPathsOutdated reports a VM whose guest predates RenamePath and
// RemovePath.
var ErrGuestPathsOutdated = errors.New("this session's VM runs a guest older than the Cloudfield server, which cannot rename or delete files in the checkout. " +
	"The work is not lost: close the session and relaunch it, so its VM boots the current guest")

// ErrGuestSearchOutdated reports a VM whose guest predates Find and Search.
var ErrGuestSearchOutdated = errors.New("this session's VM runs a guest older than the Cloudfield server, which cannot list or search all files of the checkout. " +
	"The work is not lost: close the session and relaunch it, so its VM boots the current guest")

// newerCallErr is err of a call a guest older than the server answers
// Unimplemented, which is outdated then.
func newerCallErr(op, key string, err, outdated error) error {
	switch {
	case err == nil:
		return nil
	case status.Code(err) == codes.Unimplemented:
		return fmt.Errorf("guest: %s %s: %w", op, key, outdated)
	}
	return gitErr(op, key, err)
}

// FileDiff renders path in the checkout against the checkout's base, within
// the snapshot bound, which counts every blob.
func (g *Git) FileDiff(ctx context.Context, key, path string) (Patch, error) {
	reply, err := g.api.FileDiff(ctx, &guestpb.FileDiffRequest{Key: key, Path: path}, grpc.MaxCallRecvMsgSize(MaxPatchBytes+64<<10))
	if err != nil {
		return Patch{}, gitErr("file diff", key, err)
	}
	return checkedPatch("file diff", key, reply, 0)
}

// CountedFileDiff is FileDiff whose snapshot bound counts only the blobs
// held says the workspace repository lacks.
func (g *Git) CountedFileDiff(ctx context.Context, key, path string, held Held) (Patch, error) {
	call := &guestpb.CountedCall{Call: &guestpb.CountedCall_FileDiff{FileDiff: &guestpb.FileDiffRequest{Key: key, Path: path}}}
	reply, err := g.countedPatch(ctx, "file diff", key, call, held)
	if err != nil {
		return Patch{}, err
	}
	return checkedPatch("file diff", key, reply, 0)
}

func (g *Git) countedPatch(ctx context.Context, op, key string, call *guestpb.CountedCall, held Held) (*guestpb.PatchReply, error) {
	var reply *guestpb.PatchReply
	err := g.counted(ctx, op, key, call, held, func(out *guestpb.CountedOut) (bool, error) {
		if reply = out.GetPatch(); reply == nil {
			return false, fmt.Errorf("guest: %s %s: helper sent %T, not a diff", op, key, out.GetKind())
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if reply == nil {
		return nil, fmt.Errorf("guest: %s %s: the call ended without a diff", op, key)
	}
	return reply, nil
}

// Held answers a held query: of ids, the blobs the workspace repository's
// own object store lacks.
type Held func(ctx context.Context, ids []string) ([]string, error)

// MaxHeldQuery bounds the ids of one held query.
const MaxHeldQuery = 4096

// ErrGuestOutdated reports a VM whose guest predates the Counted call: the
// server then uses the calls that guest answers, which count every blob.
var ErrGuestOutdated = errors.New("this session's VM runs a guest older than the Cloudfield server, which counts every file of the checkout, " +
	"not only the content the workspace repository lacks. The work is not lost: close the session and relaunch it, " +
	"so its VM boots the current guest")

// counted runs call through Counted, answering each held query with held
// and handing every other message to reply until reply says it was the
// last or the guest ends the call.
func (g *Git) counted(ctx context.Context, op, key string, call *guestpb.CountedCall, held Held, reply func(*guestpb.CountedOut) (bool, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := g.api.Counted(ctx, grpc.MaxCallRecvMsgSize(MaxPatchBytes+64<<10))
	if err != nil {
		return countedErr(op, key, err)
	}
	// A failed send means the call ended; its status comes from Recv.
	_ = stream.Send(&guestpb.CountedIn{Kind: &guestpb.CountedIn_Call{Call: call}})
	for {
		out, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return countedErr(op, key, err)
		}
		query := out.GetQuery()
		if query == nil {
			done, replyErr := reply(out)
			if replyErr != nil || done {
				return replyErr
			}
			continue
		}
		ids := query.GetIds()
		if len(ids) == 0 || len(ids) > MaxHeldQuery {
			return fmt.Errorf("guest: %s %s: helper asked about %d blobs at once, not 1 to %d", op, key, len(ids), MaxHeldQuery)
		}
		missing, err := held(ctx, ids)
		if err != nil {
			return err
		}
		if err = stream.Send(&guestpb.CountedIn{Kind: &guestpb.CountedIn_Answer{Answer: &guestpb.HeldAnswer{Missing: missing}}}); err != nil {
			if _, recvErr := stream.Recv(); recvErr != nil && !errors.Is(recvErr, io.EOF) {
				return countedErr(op, key, recvErr)
			}
			return fmt.Errorf("guest: %s %s: %w", op, key, err)
		}
	}
}

func countedErr(op, key string, err error) error {
	if status.Code(err) == codes.Unimplemented {
		return fmt.Errorf("guest: %s %s: %w", op, key, ErrGuestOutdated)
	}
	return gitErr(op, key, err)
}

// Sync opens a live overlay's endpoint at the checkout. The stream it
// returns carries the overlay's protocol both ways until it is closed or
// ctx ends.
func (g *Git) Sync(ctx context.Context, key string) (io.ReadWriteCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	stream, err := g.api.Sync(ctx)
	if err == nil {
		err = stream.Send(&guestpb.SyncChunk{Key: key})
	}
	if err != nil {
		cancel()
		return nil, gitErr("sync", key, err)
	}
	return &syncStream{stream: stream, cancel: cancel}, nil
}

type syncStream struct {
	stream  grpc.BidiStreamingClient[guestpb.SyncChunk, guestpb.SyncChunk]
	cancel  context.CancelFunc
	pending []byte
}

func (s *syncStream) Read(p []byte) (int, error) {
	for len(s.pending) == 0 {
		chunk, err := s.stream.Recv()
		if err != nil {
			return 0, err
		}
		s.pending = chunk.GetData()
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

func (s *syncStream) Write(p []byte) (int, error) {
	for sent := 0; sent < len(p); {
		n := min(len(p)-sent, ObjectsChunk)
		if err := s.stream.Send(&guestpb.SyncChunk{Data: p[sent : sent+n]}); err != nil {
			return sent, err
		}
		sent += n
	}
	return len(p), nil
}

func (s *syncStream) Close() error {
	s.cancel()
	return nil
}

// GitStatus is the status the git service returns for err: a GitError
// keeps its reason.
func GitStatus(err error) error {
	var failure *GitError
	if !errors.As(err, &failure) {
		return status.Error(codes.Internal, err.Error())
	}
	st, detailErr := status.New(codes.FailedPrecondition, failure.Message).WithDetails(&guestpb.GitFailure{Reason: string(failure.Reason)})
	if detailErr != nil {
		return status.Error(codes.FailedPrecondition, failure.Message)
	}
	return st.Err()
}

func gitErr(op, key string, err error) error {
	st := status.Convert(err)
	for _, detail := range st.Details() {
		if failure, ok := detail.(*guestpb.GitFailure); ok {
			return fmt.Errorf("guest: %s %s: %w", op, key, &GitError{Reason: GitReason(truncate(failure.GetReason())), Message: truncate(st.Message())})
		}
	}
	return fmt.Errorf("guest: %s %s: %w", op, key, err)
}
