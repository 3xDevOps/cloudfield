package hostlink

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// A primary that cannot be reached is dialed again after a jittered wait
// that doubles from minBackoff to maxBackoff; one that refused this machine
// after refusedRetry.
const (
	minBackoff   = time.Second
	maxBackoff   = 30 * time.Second
	refusedRetry = 5 * time.Minute
)

// Guard keeps a host's VMs from running while the link is down. Up runs
// once a link is set up, Answered after each answered heartbeat, Down when
// the link ends; an error from Up or Answered ends the link. Unconfirmed
// goes into each report as fence_unconfirmed.
type Guard interface {
	Up() error
	Answered() error
	Down()
	Unconfirmed() string
}

// ServeOptions is what a host does with its link beyond keeping it.
type ServeOptions struct {
	// Guard, when not nil, is told of each link and each answer.
	Guard Guard
}

// linker owns the link of one host: it alone dials, and dials again, both
// of its connections.
type linker struct {
	dataDir     string
	minFreeDisk int64
	link        Link
	signer      ssh.Signer
	guard       Guard
	// heartbeat, report and grace are hostproto's; tests shorten them.
	heartbeat, report, grace, refusedRetry time.Duration

	mu     sync.Mutex
	status Status
	// writing orders the writes of status.json, which can be slow, without
	// holding mu while the file is written.
	writing sync.Mutex
}

// Serve keeps this machine's link to the primary it joined until ctx
// ends. It writes the link's state where `host status` reads it. The zero
// ServeOptions links and does nothing more.
func Serve(ctx context.Context, dataDir string, minFreeDisk int64, opts ServeOptions) error {
	l, err := newLinker(dataDir, minFreeDisk)
	if err != nil {
		return err
	}
	l.guard = opts.Guard
	l.run(ctx)
	return nil
}

func newLinker(dataDir string, minFreeDisk int64) (*linker, error) {
	if err := RefuseServerDataDir(dataDir); err != nil {
		return nil, err
	}
	link, err := ReadLink(dataDir)
	if err != nil {
		return nil, err
	}
	if _, err = os.Stat(KeyPath(dataDir)); err != nil {
		return nil, fmt.Errorf("this machine's key: %w; join again with `sudo cloudfield-server host join <address>`", err)
	}
	signer, err := sshd.LoadOrCreateHostKey(KeyPath(dataDir))
	if err != nil {
		return nil, err
	}
	return &linker{
		dataDir: dataDir, minFreeDisk: minFreeDisk, link: link, signer: signer,
		heartbeat: hostproto.HeartbeatInterval, report: hostproto.ReportInterval, grace: hostproto.Grace, refusedRetry: refusedRetry,
		status: Status{State: StateConnecting, Since: time.Now(), Primary: link.Primary, ServerID: link.ServerID, HostID: link.HostID},
	}, nil
}

func (l *linker) run(ctx context.Context) {
	l.save()
	// The status file is written on its own clock: a dial, a heartbeat or
	// a report can block for seconds, and `host status` takes a file older
	// than three report intervals for a stopped `host serve`.
	saving := make(chan struct{})
	defer func() { <-saving }()
	go func() {
		defer close(saving)
		tick := time.NewTicker(l.report)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				l.save()
			}
		}
	}()
	var backoff time.Duration
	for {
		start := time.Now()
		err := l.session(ctx)
		if ctx.Err() != nil {
			return
		}
		var wait time.Duration
		var r *Refused
		if errors.As(err, &r) {
			l.setState(StateRefused, r.Reason)
			slog.Warn("hostlink: the primary refused this machine; trying again in a while", "primary", l.link.Primary, "reason", r.Reason, "retry", l.refusedRetry)
			wait, backoff = l.refusedRetry, 0
		} else {
			if time.Since(start) >= maxBackoff {
				backoff = 0
			}
			backoff = min(max(2*backoff, minBackoff), maxBackoff)
			wait = backoff/2 + rand.N(backoff/2)
			l.setState(StateUnreachable, err.Error())
			slog.Warn("hostlink: the primary is not reachable", "primary", l.link.Primary, "error", err, "retry", wait)
		}
		if !l.wait(ctx, wait) {
			return
		}
	}
}

// wait waits d, or less if ctx ends first, which it reports.
func (l *linker) wait(ctx context.Context, d time.Duration) bool {
	done := time.NewTimer(d)
	defer done.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-done.C:
		return true
	}
}

// session dials both connections, says Hello and keeps the link until a
// connection is lost, the primary stops answering or refuses this machine.
func (l *linker) session(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	control, err := dial(ctx, l.link.Primary, l.link.ServerID, hostproto.UserLink, l.signer)
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { _ = control.Close() })()
	pc, closePC, err := primaryClient(control)
	// The SSH connection closes first: a gRPC close on a stalled link
	// waits for a write that never ends.
	defer func() {
		_ = control.Close()
		if closePC != nil {
			closePC()
		}
	}()
	if err != nil {
		return err
	}
	reply, err := hello(ctx, pc, version.String(), machineName(), bootID())
	if err != nil {
		return err
	}
	bulk, err := dial(ctx, l.link.Primary, l.link.ServerID, hostproto.UserLink, l.signer)
	if err != nil {
		return err
	}
	defer bulk.Close() //nolint:errcheck // a lost connection is reported by Wait
	defer context.AfterFunc(ctx, func() { _ = bulk.Close() })()
	if _, err := openChannel(bulk, hostproto.ChannelBulk); err != nil {
		return err
	}
	if l.guard != nil {
		if err := l.guard.Up(); err != nil {
			return err
		}
		defer l.guard.Down()
	}
	l.mu.Lock()
	l.status.Mode, l.status.PrimaryRelease, l.status.HostID = reply.GetMode(), reply.GetRelease(), reply.GetHostId()
	l.mu.Unlock()
	l.setState(StateConnected, "")
	slog.Info("hostlink: linked to the primary", "primary", l.link.Primary, "host", reply.GetHostId(), "mode", reply.GetMode(), "release", reply.GetRelease())

	lost := make(chan error, 2)
	go func() { lost <- fmt.Errorf("the control connection closed: %w", control.Wait()) }()
	go func() { lost <- fmt.Errorf("the bulk connection closed: %w", bulk.Wait()) }()
	beat := time.NewTicker(l.heartbeat)
	defer beat.Stop()
	report := time.NewTicker(l.report)
	defer report.Stop()
	// The link is replaced once grace has passed since the last answered
	// heartbeat, whatever a call in flight is doing: calls run beside the
	// loop, one of each kind at a time, so none holds this deadline back.
	silence := time.NewTimer(l.grace)
	defer silence.Stop()
	type answer struct {
		rtt time.Duration
		ok  bool
		err error
	}
	var (
		seq       uint64
		rtt       time.Duration
		heard     = time.Now()
		beats     = make(chan answer, 1)
		beating   bool
		reports   = make(chan error, 1)
		reporting = true
		bulkHeard = time.Now()
		bulkProbe = make(chan time.Time, 1)
		probing   bool
	)
	go func() { reports <- l.sendReport(ctx, pc) }()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-lost:
			return err
		case <-silence.C:
			return fmt.Errorf("the primary answered no heartbeat for %s", time.Since(heard).Round(time.Second))
		case <-beat.C:
			// The bulk connection is probed on the heartbeat's clock, so
			// it too is judged within one heartbeat of the grace period.
			if time.Since(bulkHeard) > l.grace {
				return fmt.Errorf("the bulk connection answered nothing for %s", time.Since(bulkHeard).Round(time.Second))
			}
			if !probing {
				probing = true
				go func() {
					// The primary answers every global request with a
					// refusal, which is still an answer.
					if _, _, err := bulk.SendRequest("keepalive@cloudfield", true, nil); err == nil {
						bulkProbe <- time.Now()
					}
				}()
			}
			if beating {
				continue
			}
			beating, seq = true, seq+1
			go func(seq uint64, last time.Duration) {
				took, ok, err := l.beat(ctx, pc, seq, last)
				beats <- answer{took, ok, err}
			}(seq, rtt)
		case a := <-beats:
			beating = false
			if a.err != nil {
				return a.err
			}
			if a.ok {
				rtt, heard = a.rtt, time.Now()
				silence.Reset(l.grace)
				if l.guard != nil {
					if err := l.guard.Answered(); err != nil {
						return err
					}
				}
			}
		case err := <-reports:
			reporting = false
			if err != nil {
				return err
			}
		case <-report.C:
			if !reporting {
				reporting = true
				go func() { reports <- l.sendReport(ctx, pc) }()
			}
		case at := <-bulkProbe:
			bulkHeard, probing = at, false
		}
	}
}

// beat sends one heartbeat and says whether it was answered, and in what
// round trip; err is set only when the primary refused this machine.
func (l *linker) beat(ctx context.Context, pc hostpb.PrimaryClient, seq uint64, last time.Duration) (time.Duration, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, l.grace/3)
	defer cancel()
	start := time.Now()
	reply, err := pc.Heartbeat(ctx, &hostpb.HeartbeatRequest{Seq: seq, LastRttMicros: last.Microseconds()})
	if err != nil {
		var r *Refused
		if errors.As(callError(err), &r) {
			return 0, false, r
		}
		return 0, false, nil
	}
	rtt := time.Since(start)
	l.mu.Lock()
	l.status.Mode = reply.GetMode()
	l.status.RoundTripMillis = float64(rtt.Microseconds()) / 1000
	l.mu.Unlock()
	return rtt, true, nil
}

// sendReport sends what this machine measures of itself; only a refusal
// is an error.
func (l *linker) sendReport(ctx context.Context, pc hostpb.PrimaryClient) error {
	ctx, cancel := context.WithTimeout(ctx, l.grace/3)
	defer cancel()
	m := measure(l.dataDir, l.minFreeDisk)
	if l.guard != nil {
		m.FenceUnconfirmed = l.guard.Unconfirmed()
	}
	_, err := pc.Report(ctx, m)
	var r *Refused
	if errors.As(callError(err), &r) {
		return r
	}
	return nil
}

func (l *linker) setState(state, why string) {
	l.mu.Lock()
	if l.status.State != state {
		l.status.State, l.status.Since = state, time.Now()
	}
	l.status.Error = why
	if state != StateConnected {
		l.status.RoundTripMillis = 0
	}
	l.mu.Unlock()
	l.save()
}

func (l *linker) save() {
	l.writing.Lock()
	defer l.writing.Unlock()
	l.mu.Lock()
	l.status.UpdatedAt = time.Now()
	st := l.status
	l.mu.Unlock()
	if err := writeJSON(statusPath(l.dataDir), st); err != nil {
		slog.Warn("hostlink: write the link's status", "error", err)
	}
}
