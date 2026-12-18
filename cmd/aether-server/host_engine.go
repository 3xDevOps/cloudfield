package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/egress"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostfreeze"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// hostEngine starts what answers the primary's calls on this host's session
// VMs: the VM engine, the VMs' network fenced from the primary, the egress
// proxy over the lists the primary pushes, and the call service. A machine
// without KVM serves the link with no calls. closeCalls ends the call
// service.
func hostEngine(ctx context.Context, dir string, f *hostfreeze.Freezer) (opts hostlink.ServeOptions, closeCalls func() error, err error) {
	opts, closeCalls = hostlink.ServeOptions{Guard: f}, func() error { return nil }
	if err = serversetup.CheckKVM(kvmDevice); err != nil {
		slog.Warn("host serve: this machine runs no session VMs", "error", err)
		return opts, closeCalls, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return opts, closeCalls, fmt.Errorf("host serve: find this binary for session VMs: %w", err)
	}
	ledger, measure, memory, err := hostMachine(dir)
	if err != nil {
		return opts, closeCalls, err
	}
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), server.DefaultVMKernel, nil, ledger)
	if err != nil {
		return opts, closeCalls, fmt.Errorf("host serve: open the VM image store: %w", err)
	}
	link, err := hostlink.ReadLink(dir)
	if err != nil {
		return opts, closeCalls, err
	}
	cfg := vm.Config{
		DataDir: dir, Images: images, Monitor: []string{exe, vm.MonitorCommand}, Helper: exe,
		HostCheck: func() error { return serversetup.CheckReflink(dir) },
	}
	var identity hostvm.Identity
	var team teamkey.Key
	if link.TeamSessions {
		if identity, team, err = pinnedIdentity(dir, link); err != nil {
			return opts, closeCalls, err
		}
		cfg.Teams = teamLayout(dir)
	} else if err = refuseTeamSessionsLeft(dir); err != nil {
		return opts, closeCalls, err
	}
	engine, err := vm.NewHost(cfg)
	if err != nil {
		return opts, closeCalls, err
	}
	primary, err := primaryAddrs(ctx, dir)
	if err != nil {
		return opts, closeCalls, err
	}
	if err = engine.StartNetwork(ctx, primary); err != nil {
		return opts, closeCalls, err
	}
	// The link is down until host serve reaches the primary.
	if err = engine.BlockNewConnections(ctx, true); err != nil {
		return opts, closeCalls, err
	}
	pushed := egress.NewPushed()
	proxy := egress.New(engine, pushed, noTimeline{})
	proxy.Block(primary)
	// Nothing on a host prepares the proxy for a session as a server's
	// launch does, so it listens from the start.
	if _, err = proxy.Prepare(ctx); err != nil {
		return opts, closeCalls, fmt.Errorf("host serve: start the egress proxy: %w", err)
	}
	if err = fleetlink.ClearStarting(dir); err != nil {
		return opts, closeCalls, err
	}
	gate := func(key string) (func(), error) { return fleetlink.Admit(dir, key) }
	var svc hostCalls
	if identity != nil {
		if err = refuseSessionsOfNoTeam(ctx, sessionVMs{engine}, team); err != nil {
			return opts, closeCalls, err
		}
		svc = hostvm.NewTeams(sessionVMs{engine}, pushedEgress{pushed}, freezerHolds{f}, measure, dir, identity, gate)
	} else if svc, err = hostvm.New(sessionVMs{engine}, pushedEgress{pushed}, freezerHolds{f}, measure, filepath.Join(dir, "host", "journal.jsonl"), time.Now(), gate); err != nil {
		return opts, closeCalls, err
	}
	bare, err := hostBare(ctx, dir, engine, f, svc.Reserve)
	if err != nil {
		return opts, closeCalls, errors.Join(err, svc.Close())
	}
	guard := &linkGuard{Guard: f, pushed: pushed, blocker: engine, after: linkBlockAfter, down: true}
	return hostlink.ServeOptions{Guard: guard, Calls: svc, Services: bare, SaveMemory: memory}, svc.Close, nil
}

// hostMachine is the host's disk budget and the machine its admission
// measures: as on a server with session VMs, the data filesystem keeps a
// band the size of the host's RAM free for saving the VMs' memory.
func hostMachine(dir string) (*disk.Ledger, func() scheduler.MachineStatus, uint64, error) {
	memory, err := server.SaveMemory(server.SessionRuntimeVM)
	if err != nil {
		return nil, nil, 0, err
	}
	ledger := disk.NewLedger(func() (disk.Usage, error) { return disk.Filesystem(dir) }, 0, memory)
	return ledger, func() scheduler.MachineStatus { return scheduler.MeasureMachine(0, dir, 0, memory) }, memory, nil
}

// primaryAddrs resolves the primary this host joined.
func primaryAddrs(ctx context.Context, dir string) ([]netip.Addr, error) {
	link, err := hostlink.ReadLink(dir)
	if err != nil {
		return nil, err
	}
	name, _, err := net.SplitHostPort(link.Primary)
	if err != nil {
		name = link.Primary
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", name)
	if err != nil {
		return nil, fmt.Errorf("host serve: resolve the primary %s, which the VMs must not reach: %w", name, err)
	}
	return addrs, nil
}

// linkBlockAfter is the egress proxy's recheck interval: past it with the
// link down, the host cannot confirm what the primary allows.
const linkBlockAfter = 10 * time.Second

type connBlocker interface {
	BlockNewConnections(ctx context.Context, block bool) error
}

// linkGuard tells the pushed egress lists and the VMs' network of the link
// as well as the freeze: once the link has been down for after, no VM
// opens a new connection until it is up again.
type linkGuard struct {
	hostlink.Guard
	pushed  *egress.Pushed
	blocker connBlocker
	after   time.Duration

	mu    sync.Mutex
	down  bool
	timer *time.Timer
}

// Up lets the VMs connect before the freeze hears of the link: an Up that
// fails ends the link with no Down, so it leaves them blocked, and a link
// that cannot unblock them never feeds the freeze's watchdog.
func (g *linkGuard) Up() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.blocker.BlockNewConnections(context.Background(), false); err != nil {
		return fmt.Errorf("host serve: let the VMs open connections again: %w", err)
	}
	if err := g.Guard.Up(); err != nil {
		return errors.Join(err, g.blocker.BlockNewConnections(context.Background(), true))
	}
	g.down = false
	if g.timer != nil {
		g.timer.Stop()
	}
	g.pushed.LinkUp()
	return nil
}

func (g *linkGuard) Down() {
	g.pushed.LinkDown()
	g.Guard.Down()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.down = true
	g.timer = time.AfterFunc(g.after, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if !g.down {
			return
		}
		// Nothing waits on this; the group freeze follows anyway.
		if err := g.blocker.BlockNewConnections(context.Background(), true); err != nil {
			slog.Error("host serve: the link is down and the VMs can still open connections", "error", err)
		}
	})
}

type pushedEgress struct{ *egress.Pushed }

func (p pushedEgress) Set(req *hostpb.EgressRequest) (int64, error) {
	l := egress.List{
		WorkspaceID: domain.WorkspaceID(req.GetWorkspaceId()), Isolated: req.GetIsolated(), Hosts: req.GetHosts(),
		Generation: req.GetGeneration(), Version: req.GetVersion(),
	}
	return req.GetVersion(), p.Pushed.Set(domain.RunID(req.GetRunId()), l)
}

func (p pushedEgress) Remove(run string) { p.Pushed.Remove(domain.RunID(run)) }

// freezerHolds answers a group call for the link it came on, so a thaw
// from a link that has since ended is refused.
type freezerHolds struct{ *hostfreeze.Freezer }

func (h freezerHolds) Group(ctx context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	st, err := h.Freezer.Group(ctx, hostlink.CallLink(ctx), req.GetAction())
	if err != nil {
		return nil, err
	}
	return &hostpb.GroupReply{Frozen: st.Frozen, Fenced: st.Fenced}, nil
}

func (h freezerHolds) Of(run string) (int64, []string) {
	hold := h.Freezer.Of(run)
	return hold.Generation, hold.Reasons
}

// noTimeline drops the proxy's denials: a host keeps no session timeline.
type noTimeline struct{}

func (noTimeline) Publish(_ context.Context, e events.Event) (events.Event, error) { return e, nil }
