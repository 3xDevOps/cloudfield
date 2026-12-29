package hostcall

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// closedLinkBound is how soon a call fails once the primary closes the
// connection it is on: reconnect code waits that long, at most, before it
// may resend the call.
const closedLinkBound = time.Second

type hostServer struct {
	hostpb.UnimplementedHostServer
	r *Runner
}

func (h hostServer) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return h.r.Call(ctx, req), nil
}

// oneConn is a listener that accepts conn once.
type oneConn struct {
	conn   chan net.Conn
	closed chan struct{}
}

func (l *oneConn) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *oneConn) Close() error   { close(l.closed); return nil }
func (l *oneConn) Addr() net.Addr { return &net.UnixAddr{Name: "pipe", Net: "unix"} }

// A call on a link whose connection the primary closed fails at once with
// Unavailable, so a resend is never held for ever, and goes once it has.
func TestCallOnAClosedLinkFails(t *testing.T) {
	t.Parallel()
	db, host, l := setup(t)
	release, started := make(chan struct{}), make(chan struct{})
	l.runner = openRunner(t, filepath.Join(t.TempDir(), "journal.jsonl"), func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		close(started)
		<-release
		return done(ctx, q)
	}, time.Now())
	hostEnd, primaryEnd := net.Pipe()
	lis := &oneConn{conn: make(chan net.Conn, 1), closed: make(chan struct{})}
	lis.conn <- hostEnd
	srv := grpc.NewServer()
	hostpb.RegisterHostServer(srv, hostServer{r: l.runner})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	var dialed atomic.Bool
	cc, err := grpc.NewClient("passthrough:///host",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			if dialed.Swap(true) {
				return nil, errors.New("the link is closed")
			}
			return primaryEnd, nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })

	ctx := context.Background()
	c := NewCaller(db)
	failed := make(chan error)
	go func() {
		_, cerr := c.Call(ctx, host, hostpb.NewHostClient(cc), &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "boot"})
		failed <- cerr
	}()
	<-started
	open, err := db.OpenHostOps(ctx, host)
	if err != nil || len(open) != 1 {
		t.Fatalf("open records = %v, %v", states(t, db, host), err)
	}
	if _, err = c.Resend(ctx, l, open[0]); !errors.Is(err, ErrOnItsWay) {
		t.Fatalf("Resend while the call is on its way = %v; want ErrOnItsWay", err)
	}
	closed := time.Now()
	_ = primaryEnd.Close()
	select {
	case err = <-failed:
	case <-time.After(closedLinkBound):
		t.Fatalf("the call on the closed link had not failed after %s", closedLinkBound)
	}
	// ErrUnknown carries the gRPC error as text.
	if !errors.Is(err, ErrUnknown) || !strings.Contains(err.Error(), "code = "+codes.Unavailable.String()) {
		t.Fatalf("the call on the closed link = %v after %s; want ErrUnknown from Unavailable", err, time.Since(closed))
	}
	if got := states(t, db, host); len(got) != 1 || got[0] != "boot/"+store.HostOpUnknown {
		t.Fatalf("records = %v; want the boot unknown", got)
	}
	close(release)
	reply, err := c.Resend(ctx, l, open[0])
	if err != nil || reply.GetStatus() != StatusDone || !reply.GetRepeat() {
		t.Fatalf("Resend after the link closed = %v, %v; want the call's answer", reply, err)
	}
}
