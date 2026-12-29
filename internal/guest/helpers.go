package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// HelpersCapability is what Info reports for a guest that runs its
// session's helpers beside it (engineering/vm-guest.md#helpers).
const HelpersCapability = "helpers"

// HelperKeepersCapability is what Info reports, beside HelpersCapability,
// for a guest that gives a helper root directories (HelperSpec.RootPrivate)
// and connects to a socket in one (Client.ConnectHelper): what an agent
// keeper in a helper needs.
const HelperKeepersCapability = "helper-keepers"

// HelperShownCapability is what Info reports, beside HelpersCapability, for
// a guest that reads HelperSpec.Shown. A guest without it starts the helper
// and shows it nothing.
const HelperShownCapability = "helper-shown"

// What a helper beside its session does not get, as Info.HelperLacks
// lists it. A helper that needs one of them gets a VM of its own.
const (
	// HelperLacksDocker: the nested Docker socket is hidden from the helper.
	HelperLacksDocker = "docker"
	// HelperLacksLiveDiff: the git service does not watch the helper's
	// trees; the server gets its work as the branch Git.Park publishes.
	HelperLacksLiveDiff = "live-diff"
)

// HelperPortBase is the first vsock port a helper's socket may take: the
// ports below are the session's.
const HelperPortBase = 1 << 16

// HelperRef names one life of a helper in a VM. The guest refuses a call
// whose generation or incarnation is not the one it recorded for the run.
type HelperRef struct {
	Run string
	// Generation is the VM's, as the server counts it.
	Generation  uint64
	Incarnation string
}

func (r HelperRef) proto() *guestpb.HelperRef {
	return &guestpb.HelperRef{RunId: r.Run, Generation: r.Generation, Incarnation: r.Incarnation}
}

// HelperTree is a helper's own tree of the checkout ParentKey: a linked
// worktree named Key, on Branch, which Git.Cut cuts at Commit.
type HelperTree struct {
	Key       string
	ParentKey string
	Commit    string
	Branch    string
}

// HelperFile is a file the helper finds beside its sockets, read-only.
type HelperFile struct {
	Path string
	Data []byte
}

// HelperSpec is a helper to start: its trees, the sockets only it reaches,
// each on a vsock port of its own, and the user who owns the trees. Private
// are directories of the VM the helper gets an empty one of its own over;
// beyond them, its trees, /tmp and /dev/shm, it writes nothing of the VM.
type HelperSpec struct {
	Ref     HelperRef
	Trees   []HelperTree
	Sockets []Socket
	Files   []HelperFile
	Private []string
	// Overlay are directories of the VM, such as the home, the helper sees
	// through a layer of its own: its writes there stay in the layer and
	// go with the helper.
	Overlay []string
	// Seed are files, each inside a Private directory, copied once from
	// what the VM shows there into the helper's own.
	Seed []string
	// Loopbacks are ports of the helper's own 127.0.0.1, each relayed to
	// the one of Sockets its Path names.
	Loopbacks []Loopback
	// Through are regular files beneath an Overlay directory, each reached
	// without a link, the helper writes as the session does, not into its
	// layer.
	Through []string
	// Conversations are directories beneath an Overlay directory the
	// helper's agent keeps its conversations in: the helper writes them in
	// its layer and CopyHelperHome copies their files into the VM's own.
	Conversations []string
	// Shown are directories beneath an Overlay directory the helper also
	// finds inside a Private one, where its agent looks for them.
	Shown []HelperShown
	// RootPrivate are directories directly beneath /run the helper gets an
	// empty one of its own over, root's with mode 0700, for an agent
	// keeper's socket. The guest makes one the VM lacks with that owner and
	// mode.
	RootPrivate []string
	UID, GID    int
	// Address, when valid, is the address the helper's packets leave the
	// VM under, which the host routes to the VM.
	Address netip.Addr
}

// HelperShown shows a helper the directory Dir of its layer at At as well,
// directly beneath one of its Private directories: what it writes at At
// stays in its layer at Dir.
type HelperShown struct {
	Dir, At string
}

// HelperSample is what one helper's cgroup and trees hold.
type HelperSample struct {
	Run         string
	Incarnation string
	// CPU is the time the helper's cgroup used since it was made.
	CPU    time.Duration
	Memory uint64
	Pids   uint64
	// TreeBytes is the disk the helper's trees take, measured at TreeAt,
	// which is zero before the first measurement.
	TreeBytes uint64
	TreeAt    time.Time
	Frozen    bool
}

// StartHelper makes the helper's place in the VM. A repeat for the same
// incarnation changes nothing.
func (c *Client) StartHelper(ctx context.Context, spec HelperSpec) error {
	req := &guestpb.StartHelperRequest{
		Helper: spec.Ref.proto(), Uid: uint32(spec.UID), Gid: uint32(spec.GID),
		Private: spec.Private, Overlay: spec.Overlay, Seed: spec.Seed, Through: spec.Through, Conversations: spec.Conversations,
		RootPrivate: spec.RootPrivate,
	}
	if spec.Address.IsValid() {
		req.Address = spec.Address.String()
	}
	for _, l := range spec.Loopbacks {
		req.Loopbacks = append(req.Loopbacks, &guestpb.HelperLoopback{Port: uint32(l.Port), Path: l.Path})
	}
	for _, sh := range spec.Shown {
		req.Shown = append(req.Shown, &guestpb.HelperShown{Dir: sh.Dir, At: sh.At})
	}
	for _, t := range spec.Trees {
		req.Trees = append(req.Trees, &guestpb.HelperTree{Key: t.Key, ParentKey: t.ParentKey, Commit: t.Commit, Branch: t.Branch})
	}
	for _, s := range spec.Sockets {
		req.Sockets = append(req.Sockets, &guestpb.HelperSocket{Port: s.Port, Path: s.Path})
	}
	for _, f := range spec.Files {
		req.Files = append(req.Files, &guestpb.HelperFile{Path: f.Path, Data: f.Data})
	}
	if _, err := c.api.StartHelper(ctx, req); err != nil {
		return fmt.Errorf("guest: start helper %s: %w", spec.Ref.Run, err)
	}
	return nil
}

// FreezeHelper freezes or thaws the helper's processes alone.
func (c *Client) FreezeHelper(ctx context.Context, ref HelperRef, frozen bool) error {
	if _, err := c.api.FreezeHelper(ctx, &guestpb.FreezeHelperRequest{Helper: ref.proto(), Frozen: frozen}); err != nil {
		return fmt.Errorf("guest: freeze helper %s: %w", ref.Run, err)
	}
	return nil
}

// QuiesceHelper refuses the helper new processes and freezes it, before
// its trees are preserved.
func (c *Client) QuiesceHelper(ctx context.Context, ref HelperRef) error {
	if _, err := c.api.QuiesceHelper(ctx, &guestpb.QuiesceHelperRequest{Helper: ref.proto()}); err != nil {
		return fmt.Errorf("guest: quiesce helper %s: %w", ref.Run, err)
	}
	return nil
}

// SetHelperFiles makes files the files of the helper's session directory:
// one that is not among them is removed.
func (c *Client) SetHelperFiles(ctx context.Context, ref HelperRef, files []HelperFile) error {
	req := &guestpb.SetHelperFilesRequest{Helper: ref.proto()}
	for _, f := range files {
		req.Files = append(req.Files, &guestpb.HelperFile{Path: f.Path, Data: f.Data})
	}
	if _, err := c.api.SetHelperFiles(ctx, req); err != nil {
		return fmt.Errorf("guest: set the files of helper %s: %w", ref.Run, err)
	}
	return nil
}

// HelperCopy is what CopyHelperHome did, by path in the VM: the files the
// VM holds from the helper, those it held from someone else and kept, and
// what was refused, each with its reason. Dropped is a copy that stands
// for the helper's quiesce though it left something behind.
type HelperCopy struct {
	Copied, Kept []string
	Refused      map[string]string
	Dropped      bool
}

// CopyHelperHome copies the files of a quiesced helper's conversation
// directories from its layer into the VM's own directories. With a
// refusal the helper cannot be removed, unless discard says to leave
// behind what was refused or failed.
func (c *Client) CopyHelperHome(ctx context.Context, ref HelperRef, discard bool) (HelperCopy, error) {
	reply, err := c.api.CopyHelperHome(ctx, &guestpb.CopyHelperHomeRequest{Helper: ref.proto(), Discard: discard})
	if err != nil {
		return HelperCopy{}, fmt.Errorf("guest: copy the conversations of helper %s: %w", ref.Run, err)
	}
	out := HelperCopy{Copied: reply.GetCopied(), Kept: reply.GetKept(), Dropped: reply.GetDropped(), Refused: map[string]string{}}
	for _, r := range reply.GetRefused() {
		out.Refused[r.GetPath()] = r.GetReason()
	}
	return out, nil
}

// MaxConversationBytes bounds the files of one conversation that
// ReadHelperConversation sends and WriteHomeFiles takes.
const MaxConversationBytes = 64 << 20

// ReadHelperConversation gives take the regular files of a quiesced
// helper's layer that match patterns, paths relative to the helper's home:
// a call with a path starts that file, those that follow without one carry
// more of it. Nothing take got is whole unless the call returns nil.
func (c *Client) ReadHelperConversation(ctx context.Context, ref HelperRef, patterns []string, take func(path string, data []byte) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.api.ReadHelperConversation(ctx, &guestpb.ReadHelperConversationRequest{Helper: ref.proto(), Patterns: patterns})
	for err == nil {
		var chunk *guestpb.HomeFileChunk
		if chunk, err = stream.Recv(); errors.Is(err, io.EOF) {
			return nil
		}
		if err == nil {
			if takeErr := take(chunk.GetPath(), chunk.GetData()); takeErr != nil {
				return takeErr
			}
		}
	}
	return fmt.Errorf("guest: read the conversation of helper %s: %w", ref.Run, err)
}

// WriteHomeFiles writes the files that files sends, each started by a call
// with its path relative to home, beneath the directory home of the VM as
// that directory's owner. It replaces nothing: kept lists the files the
// home held already. The caller sends it before the session's agent
// starts. A failed call leaves none of its files.
func (c *Client) WriteHomeFiles(ctx context.Context, home string, files func(send func(path string, data []byte) error) error) (written, kept []string, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.api.WriteHomeFiles(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("guest: write files beneath %s: %w", home, err)
	}
	first := home
	err = files(func(path string, data []byte) error {
		chunk := &guestpb.WriteHomeFilesChunk{Home: first, File: &guestpb.HomeFileChunk{Path: path, Data: data}}
		first = ""
		return stream.Send(chunk)
	})
	// A send that failed with io.EOF means the call ended; its status
	// comes with the reply.
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	reply, err := stream.CloseAndRecv()
	if err != nil {
		return nil, nil, fmt.Errorf("guest: write files beneath %s: %w", home, err)
	}
	return reply.GetWritten(), reply.GetKept(), nil
}

// RemoveHelper ends a quiesced helper and removes what StartHelper made.
// It refuses while Git.Park has not parked every tree, and while a helper
// with conversation directories has no CopyHelperHome for its quiesce.
func (c *Client) RemoveHelper(ctx context.Context, ref HelperRef) error {
	if _, err := c.api.RemoveHelper(ctx, &guestpb.RemoveHelperRequest{Helper: ref.proto()}); err != nil {
		return fmt.Errorf("guest: remove helper %s: %w", ref.Run, err)
	}
	return nil
}

// HelperStats returns a sample of every helper the guest holds.
func (c *Client) HelperStats(ctx context.Context) ([]HelperSample, error) {
	reply, err := c.api.HelperStats(ctx, &guestpb.HelperStatsRequest{})
	if err != nil {
		return nil, fmt.Errorf("guest: helper stats: %w", err)
	}
	samples := make([]HelperSample, 0, len(reply.GetHelpers()))
	for _, h := range reply.GetHelpers() {
		s := HelperSample{
			Run: truncate(h.GetRunId()), Incarnation: truncate(h.GetIncarnation()),
			CPU: time.Duration(h.GetCpuUsageNanos()), Memory: h.GetMemoryBytes(), Pids: h.GetPids(),
			TreeBytes: h.GetTreeBytes(), Frozen: h.GetFrozen(),
		}
		if at := h.GetTreeUnixNanos(); at > 0 {
			s.TreeAt = time.Unix(0, at)
		}
		samples = append(samples, s)
	}
	return samples, nil
}
