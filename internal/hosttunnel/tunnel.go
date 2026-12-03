// Package hosttunnel carries the connections between a primary and the
// session VMs on its hosts, one SSH channel per connection on the host's
// control connection: guest streams the primary opens to a port in a VM,
// and streams a VM opens to a socket on the primary. Both ends live here.
package hosttunnel

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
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

// pipe copies between a and b until either side ends, then closes both:
// none of the services on a tunnel half-closes.
func pipe(a, b io.ReadWriteCloser) {
	var once sync.Once
	closeBoth := func() {
		_ = a.Close()
		_ = b.Close()
	}
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(a, b)
		once.Do(closeBoth)
		done <- struct{}{}
	}()
	_, _ = io.Copy(b, a)
	once.Do(closeBoth)
	<-done
}
