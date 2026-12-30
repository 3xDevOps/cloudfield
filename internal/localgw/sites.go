package localgw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/localops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type siteKey struct {
	target string
	port   int
}

// One poller per run, independent of the dashboard pane or request that
// registered it. The gateway lock protects registration and stop preferences;
// the watch lock serializes discoveries and explicit opens for this run only.
type siteWatch struct {
	ctx      context.Context
	cancel   context.CancelFunc
	target   string
	discover bool // protected by localState.mu; only forward.watch opts in
	mu       sync.Mutex
	ports    map[int]siteCandidate
	next     int
}

type siteCandidate struct {
	manual   bool // a person chose this HTTP service even if its root is not a page
	listener protocol.DevPort
	retryAt  time.Time // zero after a conclusive probe or a manual open
	backoff  time.Duration
	previous int // released local port during a short restart
	expires  time.Time
}

const sitePoll = 5 * time.Second

func (g *Gateway) localForwardWatch(_ *http.Request, body []byte) (any, *protocol.Error) {
	var params protocol.DevPortListParams
	if perr := decodeParams(body, &params); perr != nil {
		return nil, perr
	}
	if strings.TrimSpace(params.RunID) == "" {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "run_id is required"}
	}
	g.watchSites(params.RunID, true)
	return struct{}{}, nil
}

func (g *Gateway) watchSites(runID string, discover bool) *siteWatch {
	g.local.switching.RLock()
	defer g.local.switching.RUnlock()
	g.local.mu.Lock()
	defer g.local.mu.Unlock()
	target := cli.RunForwardTarget(runID)
	if watch := g.local.watches[target]; watch != nil {
		watch.discover = watch.discover || discover
		return watch
	}
	ctx, cancel := context.WithCancel(g.ctx)
	watch := &siteWatch{ctx: ctx, cancel: cancel, target: target, discover: discover, ports: make(map[int]siteCandidate)}
	if g.local.watches == nil {
		g.local.watches = make(map[string]*siteWatch)
	}
	g.local.watches[target] = watch
	go watch.run(g, runID, discover)
	return watch
}

func (w *siteWatch) run(g *Gateway, runID string, immediate bool) {
	// Manual opens already check the selected port. Give the first open
	// time to finish before checking for disappeared listeners.
	delay := sitePoll
	if immediate {
		delay = 0
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-timer.C:
			w.poll(g, runID)
			timer.Reset(sitePoll)
		}
	}
}

func (w *siteWatch) poll(g *Gateway, runID string) {
	w.mu.Lock()
	g.local.mu.Lock()
	discover := w.discover
	if !discover && len(w.ports) == 0 && g.local.watches[w.target] == w {
		delete(g.local.watches, w.target)
		w.cancel()
	}
	g.local.mu.Unlock()
	w.mu.Unlock()
	if w.ctx.Err() != nil {
		return
	}
	// The discovery decision belongs to this specific authorized result:
	// an opt-in arriving mid-call must not promote a teammate's listing.
	params, _ := json.Marshal(protocol.DevPortListParams{DevRunParams: protocol.DevRunParams{RunID: runID}, OwnedOnly: discover})
	result, perr := g.cfg.Backend.Call(w.ctx, protocol.MethodDevPortList, params)
	if perr != nil {
		switch perr.Code {
		case protocol.CodeNotFound, protocol.CodeDenied, protocol.CodeInvalidState, protocol.CodeMethodNotFound, protocol.CodeInvalidParams:
			w.retire(g)
		}
		return
	}
	var list protocol.DevPortListResult
	if json.Unmarshal(result, &list) == nil {
		w.update(g, list.Ports, discover, time.Now())
	}
}

func (w *siteWatch) retire(g *Gateway) {
	w.cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	g.local.switching.RLock()
	defer g.local.switching.RUnlock()
	g.local.mu.Lock()
	if g.local.watches[w.target] != w {
		g.local.mu.Unlock()
		return
	}
	for port := range w.ports {
		g.local.forward.StopSite(w.target, port)
	}
	delete(g.local.watches, w.target)
	g.local.mu.Unlock()
}

// Process names are best effort. A dev server may choose an ephemeral port
// or live in a different PID namespace; verify the protocol, not its name.
func webCandidate(p protocol.DevPort) bool {
	addr, err := netip.ParseAddr(p.Address)
	if err != nil || (!addr.IsUnspecified() && !addr.IsGlobalUnicast() && addr != netip.IPv6Loopback() && p.Address != "127.0.0.1") {
		return false
	}
	switch p.Port {
	case 1455, 2375, 2376, 3306, 5432, 5672, 6379, 9222, 9229, 11211, 27017:
		return false
	}
	switch strings.ToLower(p.Process) {
	case "sshd", "postgres", "mysqld", "mariadbd", "redis-server", "mongod", "docker-proxy", "chromium", "chrome", "chrome-headless-shell", "firefox", "cloudfield-internal":
		return false
	}
	return p.Port >= 1024 || p.Port == 80 || p.Port == 443
}

func (w *siteWatch) update(g *Gateway, ports []protocol.DevPort, discover bool, now time.Time) {
	current := make(map[int]protocol.DevPort, len(ports))
	for _, p := range ports {
		current[p.Port] = p
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	g.local.switching.RLock()
	if w.ctx.Err() == nil {
		for port, candidate := range w.ports {
			p, listed := current[port]
			changed := listed && candidate.listener.Address != "" && p != candidate.listener
			if candidate.previous != 0 {
				if !now.Before(candidate.expires) || (changed && !discover) {
					delete(w.ports, port)
				}
				continue
			}
			if !listed || changed {
				delete(w.ports, port)
				if site, ok := g.local.forward.Lookup(w.target, port); ok && site.Scheme != "" {
					// Close immediately: another service may take the port. Keep
					// the URL preference, never an unverified listening tunnel.
					g.local.forward.StopSite(w.target, port)
					if !changed || discover {
						w.ports[port] = siteCandidate{listener: candidate.listener, manual: candidate.manual && !changed, retryAt: now, previous: site.LocalPort, expires: now.Add(4 * sitePoll)}
					}
				}
				continue
			}
			if candidate.listener.Address == "" {
				candidate.listener = p
				w.ports[port] = candidate
			}
			if !discover {
				if _, active := g.local.forward.Lookup(w.target, port); !active {
					delete(w.ports, port)
				}
			}
		}
	}
	g.local.switching.RUnlock()
	if len(ports) == 0 || (!discover && len(w.ports) == 0) {
		return
	}

	// Bound both time and attempts. Resume where this pass stopped so
	// slow starters cannot starve other listeners or delay lifecycle polls.
	ctx, cancel := context.WithTimeout(w.ctx, 4*time.Second)
	defer cancel()
	remaining := 8
	for range ports {
		if remaining == 0 || ctx.Err() != nil {
			break
		}
		p := ports[w.next%len(ports)]
		w.next = (w.next + 1) % len(ports)
		prior, checked := w.ports[p.Port]
		restore := prior.manual && prior.previous != 0 && (prior.listener.Address == "" || prior.listener == p)
		if !restore && ((!discover && prior.previous == 0) || !webCandidate(p)) {
			continue
		}
		if !checked || (!prior.retryAt.IsZero() && !now.Before(prior.retryAt)) {
			candidate := siteCandidate{listener: p, manual: restore}
			if _, err := w.start(ctx, g, p.Port, prior.previous, false, !restore); err != nil {
				candidate.previous, candidate.expires = prior.previous, prior.expires
				candidate.backoff = min(time.Minute, max(sitePoll, prior.backoff*2))
				candidate.retryAt = now.Add(candidate.backoff)
			}
			w.ports[p.Port] = candidate
			remaining--
		}
	}
}

func (g *Gateway) localForwardSite(r *http.Request, body []byte) (any, *protocol.Error) {
	var params struct {
		Target string `json:"target"`
		Port   int    `json:"port"`
		// KeepStopped refuses a site the member turned off, for a caller that only wants to open it.
		KeepStopped bool `json:"keep_stopped"`
	}
	if perr := decodeParams(body, &params); perr != nil {
		return nil, perr
	}
	runID, ok := strings.CutPrefix(params.Target, "run:")
	if !ok || strings.TrimSpace(runID) == "" || params.Port < 1 || params.Port > 65535 {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "expected a run:<session-id> target and a port between 1 and 65535"}
	}
	if params.KeepStopped {
		g.local.mu.Lock()
		stopped := g.local.stoppedSites[siteKey{params.Target, params.Port}]
		g.local.mu.Unlock()
		if stopped {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("forwarding of port %d is turned off", params.Port)}
		}
	}
	w := g.watchSites(runID, false)
	w.mu.Lock()
	defer w.mu.Unlock()
	ctx, cancel := context.WithCancel(w.ctx)
	defer cancel()
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	prior := w.ports[params.Port]
	if !time.Now().Before(prior.expires) {
		prior.previous = 0
	}
	site, err := w.start(ctx, g, params.Port, prior.previous, true, false)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: err.Error()}
	}
	w.ports[params.Port] = siteCandidate{listener: prior.listener, manual: true}
	return struct {
		localops.ForwardSession
		State string `json:"state"`
	}{site, "active"}, nil
}

// start runs with w.mu held. Neither a relink nor a stop has to wait for a
// probe; check both again before publishing a listener.
func (w *siteWatch) start(ctx context.Context, g *Gateway, port, previous int, manual, requirePage bool) (localops.ForwardSession, error) {
	key := siteKey{w.target, port}
	g.local.mu.Lock()
	if err := ctx.Err(); err != nil {
		g.local.mu.Unlock()
		return localops.ForwardSession{}, err
	}
	if !manual && g.local.stoppedSites[key] {
		g.local.mu.Unlock()
		return localops.ForwardSession{}, nil
	}
	active, found := g.local.forward.Lookup(w.target, port)
	g.local.mu.Unlock()
	if found && (!manual || active.Scheme != "") {
		return active, nil
	}
	dial := g.forwardDial(w.ctx, w.target, uint32(port))
	scheme, err := localops.DetectSite(ctx, port, dial, requirePage)
	if err != nil {
		if !manual {
			return localops.ForwardSession{}, err
		}
		var networkErr net.Error
		switch {
		case errors.Is(err, context.DeadlineExceeded), errors.As(err, &networkErr) && networkErr.Timeout():
			return localops.ForwardSession{}, fmt.Errorf("timed out checking port %d; wait for the website to finish starting and try again", port)
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			return localops.ForwardSession{}, fmt.Errorf("port %d closed the connection before answering; check that the website is running", port)
		default:
			return localops.ForwardSession{}, fmt.Errorf("cannot connect to session port %d: %w", port, err)
		}
	}
	if scheme == "" {
		if !manual {
			return localops.ForwardSession{}, nil
		}
		return localops.ForwardSession{}, fmt.Errorf("port %d did not answer HTTP or HTTPS", port)
	}
	g.local.mu.Lock()
	defer g.local.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return localops.ForwardSession{}, err
	}
	if !manual && g.local.stoppedSites[key] {
		return localops.ForwardSession{}, nil
	}
	local, err := g.local.forward.EnsureSite(w.target, port, previous, scheme, dial)
	if err != nil {
		return localops.ForwardSession{}, err
	}
	delete(g.local.stoppedSites, key)
	return localops.ForwardSession{Target: w.target, Port: port, LocalPort: local, Scheme: scheme}, nil
}
