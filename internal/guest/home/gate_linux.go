package home

import (
	"context"
	"path"
	"strconv"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// gate refuses a call that changes a file, every kept call but the lock
// calls, when it carries a LocksKey stamp other than the current
// "<service>.<lock_gen>": its locks have lapsed or were taken from another
// run of the service. The refusal is FailedPrecondition with the current
// stamp in the header; the call neither runs nor reaches kept, so it keeps
// nothing and moves no done-below. A call it lets through holds genMu's
// read side until it returns, so no lapse comes while it runs.
func (s *server) gate(service string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		method := path.Base(info.FullMethod)
		md, _ := metadata.FromIncomingContext(ctx)
		stamp := md.Get(LocksKey)
		if len(stamp) == 0 || !mutating[method] || lockCalls[method] {
			return handler(ctx, req)
		}
		s.genMu.RLock()
		defer s.genMu.RUnlock()
		// A call queued behind a lapse may have been given up meanwhile.
		if err := ctx.Err(); err != nil {
			return nil, status.FromContextError(err).Err()
		}
		current := service + "." + strconv.FormatUint(s.lockGen, 10)
		if len(stamp) != 1 || stamp[0] != current {
			_ = grpc.SetHeader(ctx, metadata.Pairs(ServiceKey, service, LocksKey, current))
			return nil, status.Errorf(codes.FailedPrecondition, "%s: the locks it was stamped with are gone; they are now %s", method, current)
		}
		return handler(ctx, req)
	}
}
