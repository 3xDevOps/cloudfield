// Scratch reviewer benchmark, not part of the repository: the cost of the
// per-connect scan in internal/edge/relay/connect.go (for _, o := range
// r.conns, two field compares) at the model's connection counts.
package rvscan

import (
	"fmt"
	"testing"
)

type conn struct {
	id, serverID, deviceID, carrier, kind string
	pad                                   [200]byte
}

func BenchmarkScan(b *testing.B) {
	for _, n := range []int{3840, 38400, 100000} {
		m := map[string]*conn{}
		for i := 0; i < n; i++ {
			m[fmt.Sprint("c", i)] = &conn{id: fmt.Sprint("c", i), serverID: fmt.Sprint("s", i%10000), deviceID: fmt.Sprint("d", i), kind: "ssh"}
		}
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			per, dev := 0, 0
			for b.Loop() {
				for _, o := range m {
					if o.serverID == "s42" && o.kind != "http" {
						per++
					}
					if o.deviceID == "d42" && (o.carrier == "" || o.serverID == "s42") {
						dev++
					}
				}
			}
			_ = per + dev
		})
	}
}
