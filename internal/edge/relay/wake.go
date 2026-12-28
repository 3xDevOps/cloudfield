package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// Waker starts the claimed server serverID, which holds no control
// channel. A nil error means the start was accepted, not that the server
// is up: the relay learns that when the server enrolls.
type Waker interface {
	Wake(ctx context.Context, serverID string) error
}

const (
	// wakeHold is how long the ssh connections to a server without a
	// control channel wait, from the first one's arrival, for the server a
	// Waker starts to enroll, and the longest one Wake call may take.
	wakeHold = 10 * time.Second
	// maxWakes bounds the servers being woken at once, edge-wide.
	maxWakes = 64
	// maxWakesPerAccount bounds the servers being woken at once for the
	// connections of one account.
	maxWakesPerAccount = 4
	// PathWake is the path a SocketWaker posts to.
	PathWake = "/v1/wake"
)

// WakeRequest is the body a SocketWaker posts.
type WakeRequest struct {
	ServerID string `json:"server_id"`
}

// wake is one server's start under way, from its Wake call until the
// server enrolls, the call fails or wakeHold passes. back is closed when
// it ends; waiters and enrolled are guarded by Relay.mu. by is the account
// whose connection began it.
type wake struct {
	by       edgeproto.Principal
	until    time.Time
	back     chan struct{}
	waiters  int
	enrolled bool
}

// awaitWake holds an ssh connection that authenticated and was admitted
// to serverID as account, which holds no control channel, while a Waker
// starts the server, and reports whether it enrolled. Connections to one server share
// one Wake call and its wakeHold: one that arrives late waits only for the
// rest of it. A server that enrolled since the connection was refused has
// enrolled. It reports false at once without a Waker, while the relay
// closes, past the server's connection limit, and for a server nobody is
// starting yet past maxWakes or the account's maxWakesPerAccount. A wake
// counts against the account that began it until it ends, whether or not
// that account's connection still waits.
func (r *Relay) awaitWake(ctx context.Context, serverID string, account edgeproto.Account) bool {
	if r.waker == nil {
		return false
	}
	r.mu.Lock()
	if reg := r.servers[serverID]; r.closing || reg != nil && reg.ctx.Err() == nil {
		enrolled := !r.closing
		r.mu.Unlock()
		return enrolled
	}
	w := r.wakes[serverID]
	if w == nil {
		by, mine := edgeproto.AccountPrincipal(account), 0
		for _, other := range r.wakes {
			if other.by == by {
				mine++
			}
		}
		if len(r.wakes) >= maxWakes || mine >= maxWakesPerAccount {
			r.mu.Unlock()
			return false
		}
		w = &wake{by: by, until: time.Now().Add(r.wakeHold), back: make(chan struct{})}
		r.wakes[serverID] = w
		go r.runWake(serverID, w)
	}
	if w.waiters >= edgeproto.MaxSSHConnsPerServer {
		r.mu.Unlock()
		return false
	}
	w.waiters++
	r.mu.Unlock()
	select {
	case <-w.back:
	case <-ctx.Done():
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	w.waiters--
	return w.enrolled
}

// runWake makes w's Wake call and ends w when the server enrolled, the
// call failed or wakeHold passed. No client's context bounds the call: the
// connections that wait on it come and go.
func (r *Relay) runWake(serverID string, w *wake) {
	ctx, cancel := context.WithDeadline(r.ctx, w.until)
	defer cancel()
	err := r.waker.Wake(ctx, serverID)
	if err == nil {
		select {
		case <-w.back:
			return
		case <-ctx.Done():
		}
	}
	r.mu.Lock()
	if r.wakes[serverID] == w {
		delete(r.wakes, serverID)
		close(w.back)
	}
	r.mu.Unlock()
	if err != nil && r.ctx.Err() == nil {
		slog.Warn("relay: server not started for a connection", "server", serverID, "error", err)
	}
}

// wokenLocked ends serverID's wake, if one runs, as its server enrolled.
func (r *Relay) wokenLocked(serverID string) {
	if w := r.wakes[serverID]; w != nil {
		delete(r.wakes, serverID)
		w.enrolled = true
		close(w.back)
	}
}

// SocketWaker returns a Waker that posts a WakeRequest to PathWake over
// the unix socket at path, once. Any 2xx answer accepts the start; a
// redirect is not followed and refuses it like every other answer.
func SocketWaker(path string) Waker {
	return socketWaker{&http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", path)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type socketWaker struct{ client *http.Client }

func (s socketWaker) Wake(ctx context.Context, serverID string) error {
	body, err := json.Marshal(WakeRequest{ServerID: serverID})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://wake"+PathWake, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("wake socket: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	text, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("wake socket: %s: %s", resp.Status, strings.TrimSpace(string(text)))
	}
	return nil
}
