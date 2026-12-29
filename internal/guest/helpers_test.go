package guest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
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
	if _, err = c.ConnectHelper(t.Context(), ref, "keeper", "/run/cloudfield-acp/k1/keeper.sock"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("ConnectHelper on a guest without it: %v", err)
	}
	if _, err = c.Connect(t.Context(), "keeper", "/run/cloudfield-acp/k1/keeper.sock"); err != nil {
		t.Fatalf("Connect on the same guest: %v", err)
	}
}

// budgetServer refuses every disk budget with a message of its own.
type budgetServer struct {
	guestpb.UnimplementedGuestServer
	message string
}

func (s budgetServer) DiskBudget(context.Context, *guestpb.DiskBudgetRequest) (*guestpb.DiskBudgetReply, error) {
	return nil, status.Error(codes.Internal, s.message)
}

// A guest's refusal of a disk budget keeps its code, and the server keeps
// no more of its words than of any other string a helper sends.
func TestADiskBudgetRefusalIsCutToSize(t *testing.T) {
	long := strings.Repeat("x", 4*infoLimit)
	c, err := NewClient(serve(t, func(s *grpc.Server) { guestpb.RegisterGuestServer(s, budgetServer{message: long}) }))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	err = c.DiskBudget(t.Context(), 1<<30, 1<<29)
	if status.Code(err) != codes.Internal || len(err.Error()) > 2*infoLimit {
		t.Fatalf("a long refusal = %d bytes, code %s; want the code kept and the words cut", len(err.Error()), status.Code(err))
	}
}
