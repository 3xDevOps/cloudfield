package guest

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// connectServer answers Connect and not ConnectHelper, as a guest from
// before ConnectHelper does.
type connectServer struct {
	guestpb.UnimplementedGuestServer
}

func (connectServer) Connect(context.Context, *guestpb.ConnectRequest) (*guestpb.ConnectReply, error) {
	return &guestpb.ConnectReply{}, nil
}

// A guest without ConnectHelper answers UNIMPLEMENTED, which the caller
// reads as a guest that cannot reach a helper's socket.
func TestConnectHelperOnAGuestWithoutItIsUnsupported(t *testing.T) {
	c, err := NewClient(serve(t, func(s *grpc.Server) { guestpb.RegisterGuestServer(s, connectServer{}) }))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	ref := HelperRef{Run: "ha", Generation: 1, Incarnation: "one"}
	if _, err = c.ConnectHelper(t.Context(), ref, "keeper", "/run/aether-acp/k1/keeper.sock"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("ConnectHelper on a guest without it: %v", err)
	}
	if _, err = c.Connect(t.Context(), "keeper", "/run/aether-acp/k1/keeper.sock"); err != nil {
		t.Fatalf("Connect on the same guest: %v", err)
	}
}
