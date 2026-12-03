//go:build edgescale

package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// common are the flags every measurement takes.
type common struct {
	outDir string
	tls    bool
	procs  int
	cpus   string
	runs   int
	record bool
	// dataRoot holds the edge data directory: /tmp is ext4 on a virtual disk,
	// /dev/shm is tmpfs, where fsync costs nothing.
	dataRoot string
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.outDir, "out", "out", "directory for raw output")
	fs.BoolVar(&c.tls, "tls", false, "the edge serves TLS itself")
	fs.IntVar(&c.procs, "procs", 0, "GOMAXPROCS of the edge process, 0 for all CPUs")
	fs.StringVar(&c.cpus, "cpus", "", "taskset -c list for the edge process")
	fs.IntVar(&c.runs, "runs", 3, "runs")
	fs.BoolVar(&c.record, "record", false, "the edge records origins, so every enrollment changes its row")
	fs.StringVar(&c.dataRoot, "data-root", "/tmp", "parent of the edge data directory; /dev/shm for tmpfs")
}

func (c *common) startEdge(dataDir, name, listen string) (*proc, error) {
	args := []string{"-data", dataDir}
	if c.record {
		args = append(args, "-record")
	}
	return startProc(procOpts{kind: "edge", args: args, tls: c.tls, procs: c.procs, cpus: c.cpus,
		logTo: filepath.Join(logDir(), name+".edge.log"), listen: listen})
}

func (c *common) tempData() (string, error) { return os.MkdirTemp(c.dataRoot, "edgescale-") }

// logDir holds the children's stderr, one line per enrollment: too large to
// keep with the raw output.
func logDir() string {
	_ = os.MkdirAll("/tmp/edgescale-logs", 0o755)
	return "/tmp/edgescale-logs"
}

func ints(list string) []int {
	if strings.TrimSpace(list) == "" {
		return nil
	}
	var out []int
	for _, f := range strings.Split(list, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

func waitFor(what string, limit time.Duration, cond func() bool) error {
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: not within %s", what, limit)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

// cmdIdle: memory and goroutines of the edge per idle enrolled server.
func cmdIdle(args []string) error {
	fs := flag.NewFlagSet("idle", flag.ExitOnError)
	var c common
	c.register(fs)
	steps := fs.String("steps", "1000,5000,10000", "numbers of servers, ascending")
	settle := fs.Duration("settle", 25*time.Second, "wait at each step before reading; pings go every 20 s")
	name := fs.String("name", "idle", "output name")
	_ = fs.Parse(args)
	o, err := newOut(c.outDir, *name)
	if err != nil {
		return err
	}
	o.rec("nofile", raiseNoFile())
	ns := ints(*steps)
	dir, err := c.tempData()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p, err := c.startEdge(dir, *name, "")
	if err != nil {
		return err
	}
	t0 := time.Now()
	ids, err := seed(dir, 0, ns[len(ns)-1], false)
	if err != nil {
		return err
	}
	o.rec("seeded", map[string]any{"servers": len(ids), "seconds": time.Since(t0).Seconds()})
	p.Stop(syscall.SIGTERM)
	for run := 1; run <= c.runs; run++ {
		if p, err = c.startEdge(dir, *name, ""); err != nil {
			return err
		}
		d := newDriver(p.origin)
		ctx, cancel := context.WithCancel(context.Background())
		time.Sleep(3 * time.Second)
		base := p.Stats(true)
		o.rec("idle", map[string]any{"run": run, "servers": 0, "raw": p.Stats(false), "gc": base, "kernel": kernelNet()})
		prev := 0
		for _, n := range ns {
			t := time.Now()
			if err = d.enrollAll(ctx, ids[prev:n], 64); err != nil {
				cancel()
				return err
			}
			took := time.Since(t)
			prev = n
			time.Sleep(*settle)
			raw := p.Stats(false)
			gc := p.Stats(true)
			o.rec("idle", map[string]any{"run": run, "servers": n, "enroll_seconds": took.Seconds(), "raw": raw, "gc": gc, "kernel": kernelNet(),
				"per_server": map[string]any{
					"rss_raw_bytes":        per(raw.RSS, base.RSS, n),
					"rss_after_gc_bytes":   per(gc.RSS, base.RSS, n),
					"heap_alloc_gc_bytes":  per(gc.HeapAlloc, base.HeapAlloc, n),
					"heap_inuse_gc_bytes":  per(gc.HeapInuse, base.HeapInuse, n),
					"stack_inuse_bytes":    per(gc.StackInuse, base.StackInuse, n),
					"go_sys_bytes":         per(gc.Sys, base.Sys, n),
					"goroutines":           float64(gc.Goroutines-base.Goroutines) / float64(n),
					"fds":                  float64(gc.FDs-base.FDs) / float64(n),
					"edge_reports_servers": gc.Servers,
				}})
		}
		cancel()
		p.Stop(syscall.SIGTERM)
	}
	return nil
}

func per(now, base uint64, n int) float64 { return (float64(now) - float64(base)) / float64(n) }

// openClients opens one relayed connection per identity, conc at a time.
func openClients(ctx context.Context, d *driver, ids []*identity, conc int) ([]net.Conn, error) {
	conns := make([]net.Conn, len(ids))
	var wg sync.WaitGroup
	sem := make(chan struct{}, conc)
	var first atomic.Value
	for i, id := range ids {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			ws, err := d.connect(cctx, id)
			if err != nil {
				first.CompareAndSwap(nil, err)
				return
			}
			conns[i] = websocket.NetConn(ctx, ws, websocket.MessageBinary)
		})
	}
	wg.Wait()
	if e := first.Load(); e != nil {
		return nil, e.(error)
	}
	return conns, nil
}

func discard(conns []net.Conn) {
	for _, c := range conns {
		go func() { _, _ = io.Copy(io.Discard, c) }()
	}
}

// pump writes chunk-sized writes into every conn until stop is closed.
func pump(conns []net.Conn, chunk int, stop <-chan struct{}) *sync.WaitGroup {
	var wg sync.WaitGroup
	for _, c := range conns {
		wg.Go(func() {
			buf := make([]byte, chunk)
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := c.Write(buf); err != nil {
					return
				}
			}
		})
	}
	return &wg
}

func memDelta(a, b Stats, n int) map[string]any {
	return map[string]any{
		"rss_bytes":        per(b.RSS, a.RSS, n),
		"heap_alloc_bytes": per(b.HeapAlloc, a.HeapAlloc, n),
		"heap_inuse_bytes": per(b.HeapInuse, a.HeapInuse, n),
		"stack_inuse":      per(b.StackInuse, a.StackInuse, n),
		"go_sys_bytes":     per(b.Sys, a.Sys, n),
		"goroutines":       float64(b.Goroutines-a.Goroutines) / float64(n),
		"fds":              float64(b.FDs-a.FDs) / float64(n),
	}
}

// memPhases reads a child's memory before conns exist, with them idle and
// with every one streaming.
func memPhases(o *out, kind string, run, n int, p *proc, open func() (clients []net.Conn, err error), settle, stream time.Duration, chunk int) error {
	a := p.Stats(true)
	ka := kernelNet()
	clients, err := open()
	if err != nil {
		return err
	}
	discard(clients)
	time.Sleep(settle)
	bRaw := p.Stats(false)
	b := p.Stats(true)
	kb := kernelNet()
	stop := make(chan struct{})
	wg := pump(clients, chunk, stop)
	time.Sleep(stream)
	cRaw := p.Stats(false)
	kc := kernelNet()
	cGC := p.Stats(true)
	close(stop)
	wg.Wait()
	o.rec(kind, map[string]any{"run": run, "conns": n, "chunk": chunk,
		"before": a, "idle_raw": bRaw, "idle_gc": b, "streaming_raw": cRaw, "streaming_gc": cGC,
		"kernel_before": ka, "kernel_idle": kb, "kernel_streaming": kc,
		"per_conn_idle_gc": memDelta(a, b, n), "per_conn_idle_raw": memDelta(a, bRaw, n),
		"per_conn_streaming_raw": memDelta(a, cRaw, n), "per_conn_streaming_gc": memDelta(a, cGC, n),
		"relayed_gib_during_stream": float64(cRaw.BytesRelayed-bRaw.BytesRelayed) / (1 << 30)})
	for _, c := range clients {
		go func() { _ = c.Close() }()
	}
	return nil
}

// cmdSplice: memory of the edge per open spliced connection.
func cmdSplice(args []string) error {
	fs := flag.NewFlagSet("splice", flag.ExitOnError)
	var c common
	c.register(fs)
	name := fs.String("name", "splice", "output name")
	n := fs.Int("conns", 1000, "spliced connections, one per server and device")
	settle := fs.Duration("settle", 8*time.Second, "wait before reading")
	stream := fs.Duration("stream", 10*time.Second, "how long every connection streams before reading")
	chunk := fs.Int("chunk", 32<<10, "bytes per write")
	_ = fs.Parse(args)
	o, err := newOut(c.outDir, *name)
	if err != nil {
		return err
	}
	raiseNoFile()
	dir, err := c.tempData()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p, err := c.startEdge(dir, *name, "")
	if err != nil {
		return err
	}
	ids, err := seed(dir, 0, *n, true)
	if err != nil {
		return err
	}
	p.Stop(syscall.SIGTERM)
	for run := 1; run <= c.runs; run++ {
		if p, err = c.startEdge(dir, *name, ""); err != nil {
			return err
		}
		d := newDriver(p.origin)
		ctx, cancel := context.WithCancel(context.Background())
		if err = d.enrollAll(ctx, ids, 64); err != nil {
			cancel()
			return err
		}
		time.Sleep(3 * time.Second)
		err = memPhases(o, "splice", run, *n, p, func() ([]net.Conn, error) { return openClients(ctx, d, ids, 32) }, *settle, *stream, *chunk)
		cancel()
		p.Stop(syscall.SIGTERM)
		if err != nil {
			return err
		}
	}
	return nil
}

// transfer pushes total bytes from src to dst, split evenly, and returns
// when dst has read them all.
func transfer(src, dst []net.Conn, total int64, chunk int) time.Duration {
	per := total / int64(len(src))
	var got atomic.Int64
	var wg sync.WaitGroup
	for _, c := range dst {
		wg.Go(func() {
			buf := make([]byte, 64<<10)
			var n int64
			for n < per {
				m, err := c.Read(buf)
				n += int64(m)
				got.Add(int64(m))
				if err != nil {
					return
				}
			}
		})
	}
	t0 := time.Now()
	for _, c := range src {
		go func() {
			buf := make([]byte, chunk)
			for left := per; left > 0; {
				m := int64(len(buf))
				if left < m {
					m = left
				}
				if _, err := c.Write(buf[:m]); err != nil {
					return
				}
				left -= m
			}
		}()
	}
	wg.Wait()
	return time.Since(t0)
}

func selfCPU() float64 {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return float64(ru.Utime.Nano()+ru.Stime.Nano()) / 1e9
}

func cpuRecord(o *out, kind string, extra map[string]any, p *proc, total int64, run func() time.Duration) {
	before, self0 := p.Stats(false), selfCPU()
	wall := run()
	after, self1 := p.Stats(false), selfCPU()
	user, sys := cpuSeconds(before, after)
	gib := float64(total) / (1 << 30)
	rec := map[string]any{
		"gib": gib, "wall_seconds": wall.Seconds(), "edge_user_seconds": user, "edge_sys_seconds": sys,
		"cpu_seconds_per_gib": (user + sys) / gib, "user_seconds_per_gib": user / gib, "sys_seconds_per_gib": sys / gib,
		"gib_per_second": gib / wall.Seconds(), "mib_per_second": gib * 1024 / wall.Seconds(),
		"edge_cpus_busy": (user + sys) / wall.Seconds(), "driver_cpu_seconds": self1 - self0,
		"edge_relayed_gib": float64(after.BytesRelayed-before.BytesRelayed) / (1 << 30), "loadavg": firstLine("/proc/loadavg"),
	}
	for k, v := range extra {
		rec[k] = v
	}
	o.rec(kind, rec)
}

// cmdCPU: CPU of the edge per byte relayed through its splices.
func cmdCPU(args []string) error {
	fs := flag.NewFlagSet("cpu", flag.ExitOnError)
	var c common
	c.register(fs)
	connList := fs.String("conns", "1,8,64", "parallel spliced connections")
	gib := fs.Float64("gib", 1, "GiB per run")
	chunk := fs.Int("chunk", 32<<10, "bytes per write")
	dirn := fs.String("dir", "up", "up: client to server; down: server to client")
	name := fs.String("name", "cpu", "output name")
	_ = fs.Parse(args)
	o, err := newOut(c.outDir, *name)
	if err != nil {
		return err
	}
	raiseNoFile()
	conns := ints(*connList)
	maxConns := 0
	for _, n := range conns {
		maxConns = max(maxConns, n)
	}
	dir, err := c.tempData()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p, err := c.startEdge(dir, *name, "")
	if err != nil {
		return err
	}
	defer p.Stop(syscall.SIGTERM)
	ids, err := seed(dir, 0, maxConns, true)
	if err != nil {
		return err
	}
	d := newDriver(p.origin)
	d.serverConns = make(chan net.Conn, maxConns)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err = d.enrollAll(ctx, ids, 64); err != nil {
		return err
	}
	total := int64(*gib * (1 << 30))
	for _, n := range conns {
		for run := 1; run <= c.runs; run++ {
			clients, err := openClients(ctx, d, ids[:n], 32)
			if err != nil {
				return err
			}
			servers := make([]net.Conn, n)
			for i := range servers {
				servers[i] = <-d.serverConns
			}
			src, dst := clients, servers
			if *dirn == "down" {
				src, dst = servers, clients
			}
			discard(src)
			cpuRecord(o, "cpu", map[string]any{"run": run, "conns": n, "chunk": *chunk, "dir": *dirn, "tls": c.tls, "edge_gomaxprocs": c.procs, "edge_cpus": c.cpus},
				p, total/int64(n)*int64(n), func() time.Duration { return transfer(src, dst, total, *chunk) })
			for i := range clients {
				_ = clients[i].Close()
				_ = servers[i].Close()
			}
			if err = waitFor("splices to end", 20*time.Second, func() bool { return p.Stats(false).Splices == 0 }); err != nil {
				return err
			}
		}
	}
	return nil
}

// cmdSetup: connections the edge admits per second, with edge.db in the
// loop, and its CPU per set-up and teardown.
func cmdSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	var c common
	c.register(fs)
	total := fs.Int("n", 2000, "connections per run")
	concList := fs.String("conc", "1,8,32", "clients connecting at once, each with its own device and server")
	background := fs.Int("background", 0, "idle spliced connections held open meanwhile")
	name := fs.String("name", "setup", "output name")
	_ = fs.Parse(args)
	o, err := newOut(c.outDir, *name)
	if err != nil {
		return err
	}
	raiseNoFile()
	concs := ints(*concList)
	maxConc := 0
	for _, n := range concs {
		maxConc = max(maxConc, n)
	}
	dir, err := c.tempData()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p, err := c.startEdge(dir, *name, "")
	if err != nil {
		return err
	}
	defer p.Stop(syscall.SIGTERM)
	ids, err := seed(dir, 0, maxConc+*background, true)
	if err != nil {
		return err
	}
	d := newDriver(p.origin)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err = d.enrollAll(ctx, ids, 64); err != nil {
		return err
	}
	if *background > 0 {
		held, err := openClients(ctx, d, ids[maxConc:], 32)
		if err != nil {
			return err
		}
		discard(held)
	}
	for _, conc := range concs {
		for run := 1; run <= c.runs; run++ {
			var next atomic.Int64
			var mu sync.Mutex
			var lats []time.Duration
			var errs atomic.Int64
			var firstErr atomic.Value
			before := p.Stats(false)
			t0 := time.Now()
			var wg sync.WaitGroup
			for w := 0; w < conc; w++ {
				wg.Go(func() {
					for next.Add(1) <= int64(*total) {
						t := time.Now()
						cctx, ccancel := context.WithTimeout(ctx, 30*time.Second)
						ws, err := d.connect(cctx, ids[w])
						ccancel()
						if err != nil {
							errs.Add(1)
							firstErr.CompareAndSwap(nil, err.Error())
							continue
						}
						lat := time.Since(t)
						_ = ws.Close(websocket.StatusNormalClosure, "")
						mu.Lock()
						lats = append(lats, lat)
						mu.Unlock()
					}
				})
			}
			wg.Wait()
			wall := time.Since(t0)
			after := p.Stats(false)
			user, sys := cpuSeconds(before, after)
			ok := len(lats)
			o.rec("setup", map[string]any{"run": run, "conc": conc, "n": ok, "errors": errs.Load(), "first_error": firstErr.Load(), "background_splices": *background,
				"tls": c.tls, "edge_gomaxprocs": c.procs, "edge_cpus": c.cpus,
				"wall_seconds": wall.Seconds(), "setups_per_second": float64(ok) / wall.Seconds(),
				"edge_user_ms_per_setup": user * 1000 / float64(ok), "edge_sys_ms_per_setup": sys * 1000 / float64(ok),
				"edge_cpu_ms_per_setup": (user + sys) * 1000 / float64(ok), "edge_cpus_busy": (user + sys) / wall.Seconds(),
				"p50_ms": ms(percentile(lats, 0.5)), "p90_ms": ms(percentile(lats, 0.9)), "p99_ms": ms(percentile(lats, 0.99)), "loadavg": firstLine("/proc/loadavg")})
			time.Sleep(time.Second)
		}
	}
	return nil
}

func ms(d time.Duration) float64 { return float64(d) / 1e6 }

// cmdEnroll: enrollments the edge admits per second when every server
// dials at once with no backoff, and its CPU per enrollment.
func cmdEnroll(args []string) error {
	fs := flag.NewFlagSet("enroll", flag.ExitOnError)
	var c common
	c.register(fs)
	n := fs.Int("n", 5000, "servers")
	conc := fs.Int("conc", 256, "handshakes at once")
	name := fs.String("name", "enroll", "output name")
	_ = fs.Parse(args)
	o, err := newOut(c.outDir, *name)
	if err != nil {
		return err
	}
	raiseNoFile()
	dir, err := c.tempData()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p, err := c.startEdge(dir, *name, "")
	if err != nil {
		return err
	}
	defer p.Stop(syscall.SIGTERM)
	ids, err := seed(dir, 0, *n, false)
	if err != nil {
		return err
	}
	for run := 1; run <= c.runs; run++ {
		d := newDriver(p.origin)
		ctx, cancel := context.WithCancel(context.Background())
		before := p.Stats(false)
		t0 := time.Now()
		if err = d.enrollAll(ctx, ids, *conc); err != nil {
			cancel()
			return err
		}
		wall := time.Since(t0)
		after := p.Stats(false)
		user, sys := cpuSeconds(before, after)
		o.rec("enroll", map[string]any{"run": run, "servers": *n, "conc": *conc, "tls": c.tls, "record": c.record, "edge_gomaxprocs": c.procs, "edge_cpus": c.cpus,
			"wall_seconds": wall.Seconds(), "enrollments_per_second": float64(*n) / wall.Seconds(),
			"edge_user_ms_per_enrollment": user * 1000 / float64(*n), "edge_sys_ms_per_enrollment": sys * 1000 / float64(*n),
			"edge_cpu_ms_per_enrollment": (user + sys) * 1000 / float64(*n), "edge_cpus_busy": (user + sys) / wall.Seconds(), "loadavg": firstLine("/proc/loadavg")})
		cancel()
		if err = waitFor("servers to leave", 60*time.Second, func() bool { return p.Stats(false).Servers == 0 }); err != nil {
			return err
		}
	}
	return nil
}

// cmdRegional: memory per connection and CPU per GiB of a regional relay,
// stood up alone with passes this command signs as the edge would.
func cmdRegional(args []string) error {
	fs := flag.NewFlagSet("relay", flag.ExitOnError)
	var c common
	c.register(fs)
	memConns := fs.Int("conns", 1000, "connections for the memory phases")
	connList := fs.String("cpuconns", "1,8,64", "parallel connections for the CPU runs")
	gib := fs.Float64("gib", 1, "GiB per CPU run")
	chunk := fs.Int("chunk", 32<<10, "bytes per write")
	settle := fs.Duration("settle", 8*time.Second, "wait before reading")
	stream := fs.Duration("stream", 10*time.Second, "how long every connection streams before reading")
	name := fs.String("name", "regional", "output name")
	_ = fs.Parse(args)
	o, err := newOut(c.outDir, *name)
	if err != nil {
		return err
	}
	raiseNoFile()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	start := func() (*proc, error) {
		return startProc(procOpts{kind: "regional", args: []string{"-public-key", base64.StdEncoding.EncodeToString(pub)}, tls: c.tls, procs: c.procs, cpus: c.cpus,
			logTo: filepath.Join(logDir(), *name+".relay.log")})
	}
	ctx := context.Background()
	pairs := func(p *proc, d *driver, n int) (clients, servers []net.Conn, err error) {
		clients, servers = make([]net.Conn, n), make([]net.Conn, n)
		var wg sync.WaitGroup
		sem := make(chan struct{}, 32)
		var first atomic.Value
		for i := 0; i < n; i++ {
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				id := edgeproto.NewConnID()
				now := time.Now()
				dial := func(side string) (net.Conn, error) {
					pass, err := edgeproto.SignRegionalPass(priv, edgeproto.RegionalPass{Relay: p.origin, ConnID: id, Side: side, IssuedAt: now, ExpiresAt: now.Add(edgeproto.GrantTTL)})
					if err != nil {
						return nil, err
					}
					cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
					defer cancel()
					ws, err := d.dialWS(cctx, p.origin+edgeproto.RegionalConnPath(id), http.Header{"Authorization": {"Bearer " + pass}})
					if err != nil {
						return nil, err
					}
					return websocket.NetConn(ctx, ws, websocket.MessageBinary), nil
				}
				s, err := dial(edgeproto.SideServer)
				if err == nil {
					servers[i] = s
					clients[i], err = dial(edgeproto.SideClient)
				}
				if err != nil {
					first.CompareAndSwap(nil, err)
				}
			})
		}
		wg.Wait()
		if e := first.Load(); e != nil {
			return nil, nil, e.(error)
		}
		return clients, servers, nil
	}
	for run := 1; run <= c.runs && *memConns > 0; run++ {
		p, err := start()
		if err != nil {
			return err
		}
		d := newDriver(p.origin)
		time.Sleep(2 * time.Second)
		err = memPhases(o, "regional_mem", run, *memConns, p, func() ([]net.Conn, error) {
			cl, sv, err := pairs(p, d, *memConns)
			for _, s := range sv {
				go d.sink(s)
			}
			return cl, err
		}, *settle, *stream, *chunk)
		p.Stop(syscall.SIGTERM)
		if err != nil {
			return err
		}
	}
	p, err := start()
	if err != nil {
		return err
	}
	defer p.Stop(syscall.SIGTERM)
	d := newDriver(p.origin)
	total := int64(*gib * (1 << 30))
	for _, n := range ints(*connList) {
		for run := 1; run <= c.runs; run++ {
			clients, servers, err := pairs(p, d, n)
			if err != nil {
				return err
			}
			discard(clients)
			cpuRecord(o, "regional_cpu", map[string]any{"run": run, "conns": n, "chunk": *chunk, "dir": "up", "tls": c.tls, "edge_gomaxprocs": c.procs, "edge_cpus": c.cpus},
				p, total/int64(n)*int64(n), func() time.Duration { return transfer(clients, servers, total, *chunk) })
			for i := range clients {
				_ = clients[i].Close()
				_ = servers[i].Close()
			}
			if err = waitFor("copies to end", 20*time.Second, func() bool { return p.Stats(false).Splices == 0 }); err != nil {
				return err
			}
		}
	}
	return nil
}
