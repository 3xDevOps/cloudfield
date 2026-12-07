package relay

import "net"

// Listener wraps the public listener ln for the edge's HTTPS server. An
// address block (edgeproto.RateLimitKey) holds at most addrlimit.MaxOpen
// open connections; one more is closed as soon as it is accepted.
func (r *Relay) Listener(ln net.Listener) net.Listener {
	return r.addrs.Listener(ln, func() { r.countRefusal("too many connections from one address") })
}
