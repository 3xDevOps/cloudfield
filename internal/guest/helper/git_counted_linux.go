package helper

import (
	"bufio"
	"context"
	"errors"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Counted runs the call the server's first message names. Whatever the
// engine counts meanwhile, it asks the server about on this stream.
func (s *gitService) Counted(stream grpc.BidiStreamingServer[guestpb.CountedIn, guestpb.CountedOut]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	var sendMu sync.Mutex
	send := func(out *guestpb.CountedOut) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return stream.Send(out)
	}
	held := func(_ context.Context, ids []string) ([]string, error) {
		if err := send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Query{Query: &guestpb.HeldQuery{Ids: ids}}}); err != nil {
			return nil, err
		}
		in, err := stream.Recv()
		if err != nil {
			return nil, err
		}
		answer := in.GetAnswer()
		if answer == nil {
			return nil, errors.New("the server did not answer a held query")
		}
		return answer.GetMissing(), nil
	}
	ctx := withHeld(stream.Context(), held)
	switch call := first.GetCall().GetCall().(type) {
	case *guestpb.CountedCall_Stage:
		reply, err := s.Stage(ctx, call.Stage)
		if err != nil {
			return err
		}
		return send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Stage{Stage: reply}})
	case *guestpb.CountedCall_Objects:
		req := call.Objects
		if _, err := s.workspace(req.GetKey()); err != nil {
			return err
		}
		out := bufio.NewWriterSize(countedChunks(send), guest.ObjectsChunk)
		if err := s.engine.PackNewObjects(ctx, domain.RunID(req.GetKey()), req.GetWants(), req.GetHaves(), held, out); err != nil {
			return gitStatus(err)
		}
		return out.Flush()
	case *guestpb.CountedCall_Patch:
		reply, err := s.Patch(ctx, call.Patch)
		if err != nil {
			return err
		}
		return send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Patch{Patch: reply}})
	case *guestpb.CountedCall_FileDiff:
		reply, err := s.FileDiff(ctx, call.FileDiff)
		if err != nil {
			return err
		}
		return send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Patch{Patch: reply}})
	default:
		return status.Error(codes.InvalidArgument, "a counted call of no known kind")
	}
}

// countedChunks writes pack data as Counted chunks.
type countedChunks func(*guestpb.CountedOut) error

func (send countedChunks) Write(p []byte) (int, error) {
	if err := send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Chunk{Chunk: &guestpb.Chunk{Data: p}}}); err != nil {
		return 0, err
	}
	return len(p), nil
}
