package hostlink

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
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
		return errors.New("push the freeze timer back: start-limit-hit")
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

func (g *countingGuard) counts() (int, int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ups, g.answers, g.downs
}

func startLinkWith(t *testing.T, addr, serverID string, g Guard) *linker {
	t.Helper()
	l := &linker{
		dataDir: t.TempDir(), link: Link{Primary: addr, ServerID: serverID, HostID: "host-test"}, signer: newKey(t), guard: g,
		heartbeat: 50 * time.Millisecond, report: 100 * time.Millisecond, grace: 600 * time.Millisecond, refusedRetry: 300 * time.Millisecond,
	}
	l.status = Status{State: StateConnecting, Since: time.Now()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		l.run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return l
}

// The guard hears of each link and each answered heartbeat, and its error
// replaces the link: no heartbeat goes out on it after the error.
func TestGuardErrorEndsTheLink(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	g := &countingGuard{failAnswerAfter: 3}
	l := startLinkWith(t, p.ln.Addr().String(), edgeproto.ServerID(p.key.PublicKey()), g)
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
	l := &linker{dataDir: t.TempDir(), guard: &countingGuard{}, grace: time.Second}
	c := &reportClient{}
	if err := l.sendReport(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if got, want := c.got.GetFenceUnconfirmed(), "since 2026-12-03T10:00:00Z: nft: Operation not permitted"; got != want {
		t.Fatalf("fence_unconfirmed = %q, want %q", got, want)
	}
}
