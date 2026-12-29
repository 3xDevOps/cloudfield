package hostlink

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linktest"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
)

type countingGuard struct {
	mu              sync.Mutex
	ups, answers    int
	downs           int
	failAnswerAfter int
}

func (g *countingGuard) Up() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ups++
	return nil
}

func (g *countingGuard) Answered() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.answers++
	if g.ups == 1 && g.answers == g.failAnswerAfter {
		return errors.New("feed cloudfield-host.service's watchdog: NOTIFY_SOCKET is not set")
	}
	return nil
}

func (g *countingGuard) Down() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.downs++
}

func (g *countingGuard) Unconfirmed() string {
	return "since 2026-12-03T10:00:00Z: nft: Operation not permitted"
}

func (g *countingGuard) Link() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ups == g.downs {
		return 0
	}
	return uint64(g.ups)
}

func (g *countingGuard) counts() (int, int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ups, g.answers, g.downs
}

// The guard hears of each link and each answered heartbeat, and its error
// replaces the link: no heartbeat goes out on it after the error.
func TestGuardErrorEndsTheLink(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	g := &countingGuard{failAnswerAfter: 3}
	l := startLinkWith(t, p.ln.Addr().String(), edgeproto.ServerID(p.key.PublicKey()), ServeOptions{Guard: g})
	waitStatus(t, l, "connected", func(s Status) bool { return s.State == StateConnected })
	deadline := time.Now().Add(10 * time.Second)
	for {
		ups, answers, downs := g.counts()
		if ups >= 2 && downs >= 1 && answers > 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ups %d, answers %d, downs %d; want the link replaced after the guard's error", ups, answers, downs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := p.hellos.Load(); n < 2 {
		t.Fatalf("hellos = %d; want a new link after the guard's error", n)
	}
}

type reportClient struct {
	hostpb.PrimaryClient
	got *hostpb.MachineReport
}

func (c *reportClient) Report(_ context.Context, r *hostpb.MachineReport, _ ...grpc.CallOption) (*hostpb.ReportReply, error) {
	c.got = r
	return &hostpb.ReportReply{}, nil
}

// Each report tells the primary of a freeze not confirmed.
func TestTheReportCarriesAnUnconfirmedFreeze(t *testing.T) {
	t.Parallel()
	l := &linker{dataDir: t.TempDir(), opts: ServeOptions{Guard: &countingGuard{}}, grace: time.Second}
	c := &reportClient{}
	if err := l.sendReport(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if got, want := c.got.GetFenceUnconfirmed(), "since 2026-12-03T10:00:00Z: nft: Operation not permitted"; got != want {
		t.Fatalf("fence_unconfirmed = %q, want %q", got, want)
	}
}

// linkHost answers List with the link its call came on.
type linkHost struct {
	hostpb.UnimplementedHostServer
	links chan uint64
}

func (h linkHost) List(ctx context.Context, _ *hostpb.ListRequest) (*hostpb.ListReply, error) {
	h.links <- CallLink(ctx)
	return &hostpb.ListReply{}, nil
}

// Each of the primary's calls carries the Guard's number of the link it
// came on, so a thaw sent on an old link is told apart from the new one.
func TestCallsCarryTheirLink(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	p.controls, p.downs, p.streams = make(chan *ssh.ServerConn, 4), make(chan hostpb.HostClient, 4), make(chan ssh.NewChannel, 4)
	proxy := linktest.New(t, p.ln.Addr().String())
	h := linkHost{links: make(chan uint64, 4)}
	startLinkWith(t, proxy.Addr(), edgeproto.ServerID(p.key.PublicKey()), ServeOptions{Calls: h, Guard: &countingGuard{}})
	p.setMode("named")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for want := uint64(1); want <= 2; want++ {
		calls := receive(t, "down channel", p.downs)
		if _, err := calls.List(ctx, &hostpb.ListRequest{}); err != nil {
			t.Fatalf("List on link %d: %v", want, err)
		}
		if got := receive(t, "call", h.links); got != want {
			t.Fatalf("call on link %d carried link %d", want, got)
		}
		proxy.Cut()
	}
}

// cutGuard cuts the bulk connection as the link number is read, and holds
// Down until the test is done with the control connection.
type cutGuard struct {
	*countingGuard
	cut     func()
	once    sync.Once
	downed  chan struct{}
	release chan struct{}
}

func (g *cutGuard) Down() {
	g.countingGuard.Down()
	g.once.Do(func() { close(g.downed) })
	<-g.release
}

func (g *cutGuard) Link() uint64 {
	g.cut()
	select {
	case <-g.downed:
	case <-time.After(200 * time.Millisecond):
	}
	return g.countingGuard.Link()
}

// A call carries its link even when the bulk connection drops as the down
// channel opens and the guard hears Down before the calls are served.
func TestCallsCarryTheirLinkWhenTheBulkConnectionDropsAsTheDownChannelOpens(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	p.downs, p.bulks = make(chan hostpb.HostClient, 4), make(chan *ssh.ServerConn, 4)
	h := linkHost{links: make(chan uint64, 4)}
	g := &cutGuard{countingGuard: &countingGuard{}, downed: make(chan struct{}), release: make(chan struct{})}
	g.cut = func() { _ = (<-p.bulks).Close() }
	startLinkWith(t, p.ln.Addr().String(), edgeproto.ServerID(p.key.PublicKey()), ServeOptions{Calls: h, Guard: g})
	defer close(g.release)
	p.setMode("named")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	calls := receive(t, "down channel", p.downs)
	if _, err := calls.List(ctx, &hostpb.ListRequest{}); err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := receive(t, "call", h.links); got != 1 {
		t.Fatalf("call carried link %d, want 1", got)
	}
}
