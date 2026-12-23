package localfleet

import "context"

// CallerFrom is the machine whose connection ctx's request came on.
func CallerFrom(ctx context.Context) (Caller, bool) {
	caller, ok := ctx.Value(callerKey{}).(Caller)
	return caller, ok
}
