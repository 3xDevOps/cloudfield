package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// States of a Regional.
const (
	RegionalUp   = "up"
	RegionalDown = "down"
)

const (
	// probeTimeout bounds one probe of a regional relay.
	probeTimeout = 5 * time.Second
	// maxRegionalReason bounds the reason a regional relay is down, which
	// can quote whatever the relay answered. In /readyz, which escapes a
	// byte to at most six, MaxRegionalRelays reasons of this length still
	// fit the 64 KiB that healthcheck and relays list read.
	maxRegionalReason = 512
)

// Regional is a regional relay as the edge's latest probe found it, with
// the servers holding a control channel whose latest choice it is, the
// connections it carries now and the connections handed to it since the
// edge started.
type Regional struct {
	Origin string `json:"origin"`
	// State is RegionalUp or RegionalDown, and Reason why it is down.
	State       string `json:"state"`
	Reason      string `json:"reason,omitempty"`
	Servers     int    `json:"servers"`
	Connections int    `json:"connections"`
	Handoffs    uint64 `json:"-"`
}

// regionalState is what the latest probe of a regional relay found: up,
// or the reason it is not. probed is set once a probe ended. counted is
// set once a probe found the relay up, and bytes is the total it had
// relayed then. handoffs counts the connections handed to it. The fields
// are guarded by Relay.mu.
type regionalState struct {
	up       bool
	reason   string
	probed   bool
	counted  bool
	bytes    uint64
	handoffs uint64
}

// watchRegionals probes the regional relays now and every probeInterval
// until the relay stops.
func (r *Relay) watchRegionals() {
	t := time.NewTicker(r.probeInterval)
	defer t.Stop()
	for {
		r.probeRegionals()
		select {
		case <-r.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// probeRegionals probes every regional relay at once. One failed probe
// marks a relay down and one that passes marks it up; each change is
// logged once, with the reason.
func (r *Relay) probeRegionals() {
	var wg sync.WaitGroup
	for _, origin := range r.regionalRelays {
		wg.Go(func() {
			relayed, err := r.probeRegional(r.ctx, origin)
			if r.ctx.Err() != nil {
				return
			}
			var reason string
			if err != nil {
				reason = err.Error()
			}
			if len(reason) > maxRegionalReason {
				reason = strings.ToValidUTF8(reason[:maxRegionalReason], "") + "..."
			}
			g := r.regionals[origin]
			r.mu.Lock()
			changed := !g.probed || g.up != (err == nil)
			g.up, g.reason, g.probed = err == nil, reason, true
			var carried uint64
			if err == nil {
				switch {
				// The first total is from before this edge watched: the
				// run before it counted it.
				case !g.counted:
				case relayed >= g.bytes:
					carried = relayed - g.bytes
				// The relay started again.
				default:
					carried = relayed
				}
				g.bytes, g.counted = relayed, true
			}
			r.mu.Unlock()
			r.egress.add(carried)
			switch {
			case !changed:
			case err == nil:
				slog.Info("relay: regional relay up", "regional", origin)
			default:
				slog.Warn("relay: regional relay down", "regional", origin, "reason", reason)
			}
		})
	}
	wg.Wait()
}

// probeRegional asks the regional relay at origin for its info. It returns
// the bytes the relay relayed since it started when the relay answers as
// one this edge may send servers to: one RegionalInfo.Check accepts for
// this edge's key, with a clock within edgeproto.ClockSkew of the edge's.
// Otherwise it says why not.
func (r *Relay) probeRegional(ctx context.Context, origin string) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	// A request's deadline does not end the dial it started, which can stall
	// in the TLS handshake; CloseIdleConnections does.
	defer r.probe.CloseIdleConnections()
	url := origin + edgeproto.PathRegionalInfo
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := r.probe.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GET %s answered %d %s", url, resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var info edgeproto.RegionalInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, edgeproto.MaxRequestBodySize)).Decode(&info); err != nil {
		return 0, fmt.Errorf("GET %s: %w", url, err)
	}
	skew := time.Until(info.Time)
	switch err := info.Check(origin, r.pub); {
	case errors.Is(err, edgeproto.ErrOtherEdgeKey):
		return 0, fmt.Errorf("%w; set the relay's CLOUDFIELD_EDGE_PUBLIC_KEY to the key field of %s", err, r.origin+edgeproto.PathEdgeInfo)
	case err != nil:
		return 0, err
	case skew > edgeproto.ClockSkew || skew < -edgeproto.ClockSkew:
		return 0, fmt.Errorf("clock off by %s, more than %s: set the clocks of the relay and the edge", skew.Round(time.Second), edgeproto.ClockSkew)
	}
	return info.RelayedBytes, nil
}
