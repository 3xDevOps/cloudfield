//go:build linux

package teamend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// relay is the git service of one VM as its controller reaches it: every
// call a session makes on its one checkout, each for the session's own
// ID, which the relay gives the guest as the machine's key. Any other key
// is refused as unknown, the machine's own included. What the guest says
// of the machine's key comes back as the session's ID. Cut and Park name
// a helper's tree and Switch claims a spare, neither of which a worker
// holds: they stay unimplemented.
type relay struct {
	guestpb.UnimplementedGitServer
	logical, physical string
	git               guestpb.GitClient
}

// Relay is the git service of the VM of session as its controller reaches
// it, over git, the VM's own service, which knows the checkout as key.
func Relay(session, key string, git guestpb.GitClient) guestpb.GitServer {
	return &relay{logical: session, physical: key, git: git}
}

func (r *relay) key(key string) (string, error) {
	if key != r.logical {
		return "", status.Error(codes.NotFound, "no such checkout")
	}
	return r.physical, nil
}

// named puts the machine's key in a stream's first message. Only that
// message names the checkout.
func (r *relay) named(key *string, first bool) error {
	if !first {
		if *key != "" {
			return status.Error(codes.InvalidArgument, "a later message names a checkout")
		}
		return nil
	}
	var err error
	*key, err = r.key(*key)
	return err
}

// words is text of the guest's own, with the session's ID where the
// guest named the machine's key, which ends in that ID.
func (r *relay) words(s string) string {
	return strings.ReplaceAll(s, r.physical, r.logical)
}

// back is the guest's failure as the controller reads it: the same code,
// in words, with the reason of a git failure in words too.
func (r *relay) back(err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	p := st.Proto()
	p.Message = r.words(p.GetMessage())
	for i, detail := range p.GetDetails() {
		failure := &guestpb.GitFailure{}
		if detail.UnmarshalTo(failure) != nil {
			continue
		}
		failure.Reason = r.words(failure.GetReason())
		packed, packErr := anypb.New(failure)
		if packErr != nil {
			return status.Error(codes.Internal, "the guest's failure cannot be passed on")
		}
		p.Details[i] = packed
	}
	return status.FromProto(p).Err()
}

func unary[Req, Reply any](ctx context.Context, r *relay, key *string, req *Req, call func(context.Context, *Req, ...grpc.CallOption) (*Reply, error)) (*Reply, error) {
	var err error
	if *key, err = r.key(*key); err != nil {
		return nil, err
	}
	reply, err := call(ctx, req)
	if err != nil {
		return nil, r.back(err)
	}
	return reply, nil
}

func fromGuest[Req, Msg any](r *relay, key *string, req *Req, out grpc.ServerStreamingServer[Msg], call func(context.Context, *Req, ...grpc.CallOption) (grpc.ServerStreamingClient[Msg], error)) error {
	var err error
	if *key, err = r.key(*key); err != nil {
		return err
	}
	in, err := call(out.Context(), req)
	if err != nil {
		return r.back(err)
	}
	for {
		msg, recvErr := in.Recv()
		if errors.Is(recvErr, io.EOF) {
			return nil
		}
		if recvErr != nil {
			return r.back(recvErr)
		}
		if err = out.Send(msg); err != nil {
			return err
		}
	}
}

func toGuest[Msg, Reply any](r *relay, in grpc.ClientStreamingServer[Msg, Reply], open func(context.Context, ...grpc.CallOption) (grpc.ClientStreamingClient[Msg, Reply], error), key func(*Msg) *string) error {
	out, err := open(in.Context())
	if err != nil {
		return r.back(err)
	}
	for first := true; ; first = false {
		msg, recvErr := in.Recv()
		if errors.Is(recvErr, io.EOF) {
			break
		}
		if recvErr != nil {
			return recvErr
		}
		if err = r.named(key(msg), first); err != nil {
			return err
		}
		// A failed send means the call ended; its status comes below.
		if out.Send(msg) != nil {
			break
		}
	}
	reply, err := out.CloseAndRecv()
	if err != nil {
		return r.back(err)
	}
	return in.SendAndClose(reply)
}

// bothWays passes a call's messages each way until the guest ends it.
// name checks each of the controller's and puts the machine's key in the
// first; seen, when set, rewrites each of the guest's.
func bothWays[In, Out any](r *relay, down grpc.BidiStreamingServer[In, Out], open func(context.Context, ...grpc.CallOption) (grpc.BidiStreamingClient[In, Out], error), name func(msg *In, first bool) error, seen func(*Out)) error {
	msg, err := down.Recv()
	if err != nil {
		return err
	}
	if err = name(msg, true); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(down.Context())
	defer cancel()
	up, err := open(ctx)
	if err != nil {
		return r.back(err)
	}
	refused := make(chan error, 1)
	// A failed send means the call ended; its status comes from Recv.
	if up.Send(msg) == nil {
		go func() {
			for {
				next, recvErr := down.Recv()
				if errors.Is(recvErr, io.EOF) {
					_ = up.CloseSend()
					return
				}
				if recvErr != nil {
					return
				}
				if nameErr := name(next, false); nameErr != nil {
					refused <- nameErr
					cancel()
					return
				}
				if up.Send(next) != nil {
					return
				}
			}
		}()
	}
	for {
		out, recvErr := up.Recv()
		if errors.Is(recvErr, io.EOF) {
			return nil
		}
		if recvErr != nil {
			select {
			case err = <-refused:
				return err
			default:
				return r.back(recvErr)
			}
		}
		if seen != nil {
			seen(out)
		}
		if err = down.Send(out); err != nil {
			return err
		}
	}
}

func (r *relay) Setup(ctx context.Context, req *guestpb.SetupRequest) (*guestpb.SetupReply, error) {
	if len(req.GetCheckouts()) != 1 {
		return nil, status.Error(codes.InvalidArgument, "a session on a worker has one checkout")
	}
	reply, err := unary(ctx, r, &req.Checkouts[0].Key, req, r.git.Setup)
	if err != nil {
		return nil, err
	}
	for _, reset := range reply.GetResets() {
		if reset.GetKey() != r.physical {
			return nil, status.Error(codes.Internal, "the guest answered for another checkout")
		}
		reset.Key = r.logical
		for i, note := range reset.GetNotes() {
			reset.Notes[i] = r.words(note)
		}
	}
	return reply, nil
}

// Watch passes the diff watch on. A failed snapshot's event carries the
// guest's own words.
func (r *relay) Watch(stream grpc.BidiStreamingServer[guestpb.WatchAck, guestpb.WatchEvent]) error {
	return bothWays(r, stream, r.git.Watch,
		func(ack *guestpb.WatchAck, first bool) error { return r.named(&ack.Key, first) },
		func(ev *guestpb.WatchEvent) {
			if kind, ok := ev.GetKind().(*guestpb.WatchEvent_Diff); ok {
				kind.Diff = r.diff(kind.Diff)
			}
		})
}

// diff is a run.diff payload with the words of its not_current rewritten.
// Every other field is the checkout's own content and stays as it is.
func (r *relay) diff(data []byte) []byte {
	if !bytes.Contains(data, []byte(r.physical)) {
		return data
	}
	var payload, state map[string]json.RawMessage
	if json.Unmarshal(data, &payload) != nil || json.Unmarshal(payload["not_current"], &state) != nil {
		return data
	}
	changed := false
	for field, raw := range state {
		var text string
		if json.Unmarshal(raw, &text) != nil || !strings.Contains(text, r.physical) {
			continue
		}
		rewritten, err := json.Marshal(r.words(text))
		if err != nil {
			return data
		}
		state[field], changed = rewritten, true
	}
	if !changed {
		return data
	}
	rewritten, err := json.Marshal(state)
	if err != nil {
		return data
	}
	payload["not_current"] = rewritten
	if rewritten, err = json.Marshal(payload); err != nil {
		return data
	}
	return rewritten
}

// Counted passes one counted call on. Its first message is the call, for
// the session's checkout, and no later one is.
func (r *relay) Counted(stream grpc.BidiStreamingServer[guestpb.CountedIn, guestpb.CountedOut]) error {
	return bothWays(r, stream, r.git.Counted, func(in *guestpb.CountedIn, first bool) error {
		if !first {
			if in.GetCall() != nil {
				return status.Error(codes.InvalidArgument, "a later message names a checkout")
			}
			return nil
		}
		var key *string
		switch call := in.GetCall().GetCall().(type) {
		case *guestpb.CountedCall_Stage:
			key = &call.Stage.Key
		case *guestpb.CountedCall_Objects:
			key = &call.Objects.Key
		case *guestpb.CountedCall_Patch:
			key = &call.Patch.Key
		case *guestpb.CountedCall_FileDiff:
			key = &call.FileDiff.Key
		default:
			return status.Error(codes.InvalidArgument, "a counted call of no known kind")
		}
		return r.named(key, true)
	}, nil)
}

func (r *relay) Sync(stream grpc.BidiStreamingServer[guestpb.SyncChunk, guestpb.SyncChunk]) error {
	return bothWays(r, stream, r.git.Sync,
		func(chunk *guestpb.SyncChunk, first bool) error { return r.named(&chunk.Key, first) }, nil)
}

func (r *relay) Install(in grpc.ClientStreamingServer[guestpb.InstallChunk, guestpb.InstallReply]) error {
	return toGuest(r, in, r.git.Install, func(chunk *guestpb.InstallChunk) *string { return &chunk.Key })
}

func (r *relay) WriteFile(in grpc.ClientStreamingServer[guestpb.WriteFileChunk, guestpb.WriteFileReply]) error {
	return toGuest(r, in, r.git.WriteFile, func(chunk *guestpb.WriteFileChunk) *string { return &chunk.Key })
}

func (r *relay) Objects(req *guestpb.ObjectsRequest, out grpc.ServerStreamingServer[guestpb.Chunk]) error {
	return fromGuest(r, &req.Key, req, out, r.git.Objects)
}

func (r *relay) ReadFile(req *guestpb.ReadFileRequest, out grpc.ServerStreamingServer[guestpb.FileChunk]) error {
	return fromGuest(r, &req.Key, req, out, r.git.ReadFile)
}

func (r *relay) Carry(req *guestpb.CarryRequest, out grpc.ServerStreamingServer[guestpb.CarryReply]) error {
	return fromGuest(r, &req.Key, req, out, r.git.Carry)
}

func (r *relay) Flush(ctx context.Context, req *guestpb.FlushRequest) (*guestpb.FlushReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.Flush)
}

func (r *relay) SnapshotNow(ctx context.Context, req *guestpb.SnapshotNowRequest) (*guestpb.SnapshotNowReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.SnapshotNow)
}

func (r *relay) Patch(ctx context.Context, req *guestpb.PatchRequest) (*guestpb.PatchReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.Patch)
}

func (r *relay) Head(ctx context.Context, req *guestpb.HeadRequest) (*guestpb.HeadReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.Head)
}

func (r *relay) RefreshObjects(ctx context.Context, req *guestpb.RefreshObjectsRequest) (*guestpb.RefreshObjectsReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.RefreshObjects)
}

func (r *relay) Observe(ctx context.Context, req *guestpb.ObserveRequest) (*guestpb.ObserveReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.Observe)
}

func (r *relay) Stage(ctx context.Context, req *guestpb.StageRequest) (*guestpb.StageReply, error) {
	reply, err := unary(ctx, r, &req.Key, req, r.git.Stage)
	if err != nil {
		return nil, err
	}
	reply.StagedError = r.words(reply.GetStagedError())
	return reply, nil
}

func (r *relay) ApplyTree(ctx context.Context, req *guestpb.ApplyTreeRequest) (*guestpb.ApplyTreeReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.ApplyTree)
}

func (r *relay) RestoreTree(ctx context.Context, req *guestpb.RestoreTreeRequest) (*guestpb.RestoreTreeReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.RestoreTree)
}

func (r *relay) Tree(ctx context.Context, req *guestpb.TreeRequest) (*guestpb.TreeReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.Tree)
}

func (r *relay) RenamePath(ctx context.Context, req *guestpb.RenamePathRequest) (*guestpb.PathReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.RenamePath)
}

func (r *relay) RemovePath(ctx context.Context, req *guestpb.RemovePathRequest) (*guestpb.PathReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.RemovePath)
}

func (r *relay) FileDiff(ctx context.Context, req *guestpb.FileDiffRequest) (*guestpb.PatchReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.FileDiff)
}

func (r *relay) Find(ctx context.Context, req *guestpb.FindRequest) (*guestpb.FindReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.Find)
}

func (r *relay) Search(ctx context.Context, req *guestpb.SearchRequest) (*guestpb.SearchReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.Search)
}

func (r *relay) Uncarried(ctx context.Context, req *guestpb.UncarriedRequest) (*guestpb.UncarriedReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.Uncarried)
}

// copyBack is a working copy as the controller reads it: where it is and
// why it could not be read are the guest's words.
func (r *relay) copyBack(c *guestpb.Copy) {
	c.Path, c.Broken = r.words(c.GetPath()), r.words(c.GetBroken())
}

func (r *relay) CopyAdd(ctx context.Context, req *guestpb.CopyAddRequest) (*guestpb.Copy, error) {
	reply, err := unary(ctx, r, &req.Key, req, r.git.CopyAdd)
	if err != nil {
		return nil, err
	}
	r.copyBack(reply)
	return reply, nil
}

func (r *relay) CopyList(ctx context.Context, req *guestpb.CopyListRequest) (*guestpb.CopyListReply, error) {
	reply, err := unary(ctx, r, &req.Key, req, r.git.CopyList)
	if err != nil {
		return nil, err
	}
	for _, c := range reply.GetCopies() {
		r.copyBack(c)
	}
	return reply, nil
}

func (r *relay) CopyRemove(ctx context.Context, req *guestpb.CopyRemoveRequest) (*guestpb.CopyRemoveReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.CopyRemove)
}

func (r *relay) CopyCollect(ctx context.Context, req *guestpb.CopyCollectRequest) (*guestpb.CopyCollectReply, error) {
	return unary(ctx, r, &req.Key, req, r.git.CopyCollect)
}
