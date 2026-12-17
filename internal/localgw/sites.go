package localgw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/localops"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type siteKey struct {
	target string
	port   int
}

// One poller per run, independent of the dashboard pane or request that
// registered it. The gateway lock protects registration and stop preferences;
// the watch lock serializes discoveries and explicit opens for this run only.
type siteWatch struct {
	ctx    context.Context
	cancel context.CancelFunc
	target string
	mu     sync.Mutex
	ports  map[int]protocol.DevPort
}

func (g *Gateway) localForwardWatch(_ *http.Request, body []byte) (any, *protocol.Error) {
	var params protocol.DevPortListParams
	if perr := decodeParams(body, &params); perr != nil {
		return nil, perr
	}
	if strings.TrimSpace(params.RunID) == "" {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "run_id is required"}
	}
	g.watchSites(params.RunID)
	return struct{}{}, nil
}

func (g *Gateway) watchSites(runID string) *siteWatch {
	g.local.switching.RLock()
	defer g.local.switching.RUnlock()
	g.local.mu.Lock()
	defer g.local.mu.Unlock()
	target := cli.RunForwardTarget(runID)
	if watch := g.local.watches[target]; watch != nil {
		return watch
	}
	ctx, cancel := context.WithCancel(g.ctx)
	watch := &siteWatch{ctx: ctx, cancel: cancel, target: target, ports: make(map[int]protocol.DevPort)}
	if g.local.watches == nil {
		g.local.watches = make(map[string]*siteWatch)
	}
	g.local.watches[target] = watch
	go watch.run(g, runID)
	return watch
}

func (w *siteWatch) run(g *Gateway, runID string) {
	params, _ := json.Marshal(protocol.DevPortListParams{DevRunParams: protocol.DevRunParams{RunID: runID}})
	for w.ctx.Err() == nil {
		result, perr := g.cfg.Backend.Call(w.ctx, protocol.MethodDevPortList, params)
		if perr != nil {
			switch perr.Code {
			case protocol.CodeNotFound, protocol.CodeDenied, protocol.CodeInvalidState, protocol.CodeMethodNotFound, protocol.CodeInvalidParams:
				w.retire(g)
				return
			}
		} else {
			var list protocol.DevPortListResult
			if json.Unmarshal(result, &list) == nil {
				w.update(g, list.Ports)
			}
		}
		select {
		case <-w.ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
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
	delete(g.local.watches, w.target)
	g.local.mu.Unlock()
	for port := range w.ports {
		g.local.forward.StopSite(w.target, port)
	}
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
	case "sshd", "postgres", "mysqld", "mariadbd", "redis-server", "mongod", "docker-proxy", "chromium", "chrome", "aether-internal", "cloudfield-internal":
		return false
	}
	return p.Port >= 1024 || p.Port == 80 || p.Port == 443
}

func (w *siteWatch) update(g *Gateway, ports []protocol.DevPort) {
	current := make(map[int]protocol.DevPort, len(ports))
	for _, p := range ports {
		current[p.Port] = p
	}
	w.mu.Lock()
	g.local.switching.RLock()
	if w.ctx.Err() == nil {
		for port, previous := range w.ports {
			if p, ok := current[port]; !ok || (previous.Address != "" && p != previous) {
				delete(w.ports, port)
				g.local.forward.StopSite(w.target, port)
			} else if previous.Address == "" {
				w.ports[port] = p // first listing after an explicit open
			}
		}
	}
	g.local.switching.RUnlock()
	w.mu.Unlock()

	// Bound each pass even if a run reports thousands of listeners. Cache
	// both positive and negative checks until the listener disappears or
	// changes owner. A manual open always retries a negative result.
	remaining := 8
	for _, p := range ports {
		if remaining == 0 || w.ctx.Err() != nil {
			break
		}
		if !webCandidate(p) {
			continue
		}
		w.mu.Lock()
		if _, checked := w.ports[p.Port]; !checked {
			w.ports[p.Port] = p
			_, _ = w.start(w.ctx, g, p.Port, false)
			remaining--
		}
		w.mu.Unlock()
	}
}

func (g *Gateway) localForwardSite(r *http.Request, body []byte) (any, *protocol.Error) {
	var params struct {
		Target string `json:"target"`
		Port   int    `json:"port"`
	}
	if perr := decodeParams(body, &params); perr != nil {
		return nil, perr
	}
	runID, ok := strings.CutPrefix(params.Target, "run:")
	if !ok || strings.TrimSpace(runID) == "" || params.Port < 1 || params.Port > 65535 {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "expected a run:<session-id> target and a port between 1 and 65535"}
	}
	w := g.watchSites(runID)
	w.mu.Lock()
	defer w.mu.Unlock()
	ctx, cancel := context.WithCancel(w.ctx)
	defer cancel()
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	site, err := w.start(ctx, g, params.Port, true)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: err.Error()}
	}
	if _, seen := w.ports[params.Port]; !seen {
		w.ports[params.Port] = protocol.DevPort{Port: params.Port}
	}
	return struct {
		localops.ForwardSession
		State string `json:"state"`
	}{site, "active"}, nil
}

// start runs with w.mu held. Neither a relink nor a stop has to wait for a
// probe; check both again before publishing a listener.
func (w *siteWatch) start(ctx context.Context, g *Gateway, port int, manual bool) (localops.ForwardSession, error) {
	key := siteKey{w.target, port}
	g.local.mu.Lock()
	stopped := g.local.stoppedSites[key]
	g.local.mu.Unlock()
	if !manual && stopped {
		return localops.ForwardSession{}, nil
	}
	active, found := g.local.forward.Lookup(w.target, port)
	if found && (!manual || active.Scheme != "") {
		return active, nil
	}
	dial := func() (io.ReadWriteCloser, error) {
		if err := w.ctx.Err(); err != nil {
			return nil, err
		}
		return g.cfg.Backend.Forward(w.target, uint32(port))
	}
	scheme := localops.DetectSite(ctx, port, dial)
	if scheme == "" {
		return localops.ForwardSession{}, fmt.Errorf("port %d did not answer HTTP or HTTPS", port)
	}
	g.local.mu.Lock()
	defer g.local.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return localops.ForwardSession{}, err
	}
	if !manual && g.local.stoppedSites[key] {
		return localops.ForwardSession{}, nil
	}
	local, err := g.local.forward.EnsureSite(w.target, port, scheme, dial)
	if err != nil {
		return localops.ForwardSession{}, err
	}
	delete(g.local.stoppedSites, key)
	return localops.ForwardSession{Target: w.target, Port: port, LocalPort: local, Scheme: scheme}, nil
}
