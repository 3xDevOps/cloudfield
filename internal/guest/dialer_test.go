package guest

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

type infoServer struct {
	guestpb.UnimplementedGuestServer
}

func (infoServer) Info(context.Context, *guestpb.InfoRequest) (*guestpb.InfoReply, error) {
	return &guestpb.InfoReply{Protocol: Protocol, Version: "test"}, nil
}

type flushServer struct {
	guestpb.UnimplementedGitServer
	flushed chan string
}

func (s flushServer) Flush(_ context.Context, req *guestpb.FlushRequest) (*guestpb.FlushReply, error) {
	s.flushed <- req.GetKey()
	return &guestpb.FlushReply{}, nil
}

// serve answers on a Unix socket and returns a Dialer of it, standing in
// for a host's tunnel.
func serve(t *testing.T, register func(*grpc.Server)) Dialer {
	t.Helper()
	path := filepath.Join(t.TempDir(), "guest.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	register(s)
	go func() { _ = s.Serve(l) }()
	t.Cleanup(s.Stop)
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}
}

func TestAClientReachesItsHelperOverAnyDialer(t *testing.T) {
	c, err := NewClient(serve(t, func(s *grpc.Server) { guestpb.RegisterGuestServer(s, infoServer{}) }))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if info, err := c.Ping(t.Context()); err != nil || info.Version != "test" {
		t.Errorf("ping = %+v, %v", info, err)
	}
}

func TestAGitClientReachesItsServiceOverAnyDialer(t *testing.T) {
	flushed := make(chan string, 1)
	g, err := NewGit(serve(t, func(s *grpc.Server) { guestpb.RegisterGitServer(s, flushServer{flushed: flushed}) }))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	if err = g.Flush(t.Context(), "repo0"); err != nil {
		t.Fatal(err)
	}
	if key := <-flushed; key != "repo0" {
		t.Errorf("flushed %q", key)
	}
}
