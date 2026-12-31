// Package hosttunnel carries the connections between a primary and the
// session VMs on its hosts, one SSH channel per connection on the host's
// control connection: guest streams the primary opens to a port in a VM,
// and streams a VM opens to a socket on the primary. Both ends live here.
package hosttunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"
)

// Target is a stream's payload: the run whose VM the stream belongs to,
// the generation of that VM, and the vsock port.
type Target struct {
	RunID      string `json:"run_id"`
	Generation int64  `json:"generation"`
	Port       uint32 `json:"port"`
}

func (t Target) payload() []byte {
	b, _ := json.Marshal(t)
	return b
}

func parseTarget(extra []byte) (Target, error) {
	var t Target
	if err := json.Unmarshal(extra, &t); err != nil {
		return Target{}, fmt.Errorf("hosttunnel: read the stream's target: %w", err)
	}
	if t.RunID == "" || t.Generation < 1 || t.Port == 0 {
		return Target{}, fmt.Errorf("hosttunnel: the stream names run %q generation %d port %d", t.RunID, t.Generation, t.Port)
	}
	return t, nil
}

// pipe copies between a and b, passing each side's end of input on as
// the local relays do, so a client that half-closes still gets its reply.
// It closes both once both directions end, or at once when ctx, the
// link's, ends: a cut link must not leave a stream on a stalled socket.
func pipe(ctx context.Context, a, b io.ReadWriteCloser) {
	closeBoth := func() {
		_ = a.Close()
		_ = b.Close()
	}
	defer context.AfterFunc(ctx, closeBoth)()
	done := make(chan struct{})
	go func() {
		halfCopy(a, b)
		close(done)
	}()
	halfCopy(b, a)
	<-done
	closeBoth()
}

func halfCopy(dst io.WriteCloser, src io.Reader) {
	_, _ = io.Copy(dst, src)
	if hc, ok := dst.(interface{ CloseWrite() error }); ok {
		_ = hc.CloseWrite()
	} else {
		_ = dst.Close()
	}
}

// refusalLimiter tracks runs logged in the last five seconds at one endpoint.
type refusalLimiter struct {
	recent sync.Map
}

func (l *refusalLimiter) allow(run string) bool {
	if _, loaded := l.recent.LoadOrStore(run, struct{}{}); loaded {
		return false
	}
	time.AfterFunc(5*time.Second, func() { l.recent.Delete(run) })
	return true
}
