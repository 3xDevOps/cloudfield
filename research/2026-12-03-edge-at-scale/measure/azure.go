//go:build edgescale

package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
)

func init() {
	commands["seedtpl"] = cmdSeedTpl
	commands["lg"] = cmdLG
}

// cmdSeedTpl writes n accounts with a claimed server and a device token
// each into <dir>/edge.db, the starting point of every run of lg.
func cmdSeedTpl(args []string) error {
	fs := flag.NewFlagSet("seedtpl", flag.ExitOnError)
	dir := fs.String("dir", "", "directory that gets edge.db")
	n := fs.Int("n", 1000, "servers")
	_ = fs.Parse(args)
	t := time.Now()
	st, err := edgestore.Open(filepath.Join(*dir, "edge.db"))
	if err != nil {
		return err
	}
	if err = st.Close(); err != nil {
		return err
	}
	if _, err = seed(*dir, 0, *n, true); err != nil {
		return err
	}
	fmt.Printf("seeded %d in %.1f s\n", *n, time.Since(t).Seconds())
	return nil
}

// ctl runs one command of edge-ctl.sh on the machine of the edge under test
// and returns its key=value lines; a key that repeats keeps every value.
type ctl []string

func (c ctl) cmd(args ...string) *exec.Cmd {
	return exec.Command(c[0], append(append([]string(nil), c[1:]...), args...)...)
}

func (c ctl) run(args ...string) (map[string][]string, error) {
	out, err := c.cmd(args...).CombinedOutput()
	kv := map[string][]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			kv[k] = append(kv[k], v)
		}
	}
	if err != nil {
		return kv, fmt.Errorf("edge-ctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return kv, nil
}

func (c ctl) one(kv map[string][]string, key string) string {
	if v := kv[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// clientsOf is how many clients server i has: per rounded down or up so
// that the mean is per.
func clientsOf(i int, per float64) int {
	return int(float64(i+1)*per) - int(float64(i)*per)
}

// runClient keeps one client connection to id's server: connect, hold it
// until the edge ends it, connect again after 1 s and a random part that
// doubles to 30 s while connects fail. The real client does not redial; this
// is the stand-in for a person or agent running ssh again.
func (d *driver) runClient(ctx context.Context, id *identity, up *atomic.Int64) {
	backoff := time.Second
	for ctx.Err() == nil {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		c, err := d.connect(cctx, id)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			d.count("connect: " + classify(err))
			time.Sleep(time.Second + rand.N(backoff))
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		up.Add(1)
		for {
			if _, _, err = c.Read(ctx); err != nil {
				break
			}
		}
		up.Add(-1)
		_ = c.CloseNow()
		time.Sleep(time.Second + rand.N(2*time.Second))
	}
}

func cpuLine() (busy, total uint64) {
	f := strings.Fields(firstLine("/proc/stat"))
	for i, v := range f[1:] {
		n, _ := strconv.ParseUint(v, 10, 64)
		total += n
		if i != 3 && i != 4 { // idle, iowait
			busy += n
		}
	}
	return busy, total
}

// cmdLG is the load generator of a two-machine run. It runs on machine B;
// the edge under test runs on machine A and is started, killed and read
// through -ctl, which is the ssh command line that runs edge-ctl.sh there.
// One run: A starts the edge on a copy of the seeded database, n servers
// and their clients connect, the edge is killed (or sent SIGTERM), started
// again on the disk under test, and lg times how long servers and clients
// take to be back.
func cmdLG(args []string) error {
	fs := flag.NewFlagSet("lg", flag.ExitOnError)
	outDir := fs.String("out", "out", "directory for raw output")
	name := fs.String("name", "lg", "output name")
	ctlStr := fs.String("ctl", "", "command prefix that runs edge-ctl.sh on the edge's machine, words separated by spaces")
	origin := fs.String("origin", "", "http://<edge address>:<port> the load dials")
	host := fs.String("host", "relay.example.test", "relay host the requests name (Host header); its origin is what servers sign")
	n := fs.Int("n", 1000, "servers")
	members := fs.Int("members", 5, "member entries in each server's directory")
	per := fs.Float64("clients-per-server", 0, "clients per server on average; 0 for none")
	srcBase := fs.String("src-base", "", "first of -src-count consecutive source addresses the load binds to")
	srcCount := fs.Int("src-count", 0, "number of source addresses")
	mode := fs.String("mode", "kill", "kill: SIGKILL, drain: SIGTERM")
	disk := fs.String("disk", "data", "where edge.db is during the measured run: data (the data disk) or tmpfs")
	record := fs.Bool("record", false, "the edge records origins (--retiring-pairs)")
	limit := fs.Duration("limit", 300*time.Second, "stop watching after this long from the edge listening")
	rest := fs.Duration("rest", 62*time.Second, "enrolled time before the restart; 60 s or more resets the agent's backoff")
	ramp := fs.Int("ramp", 200, "servers started per second before the restart")
	cramp := fs.Int("client-ramp", 300, "clients started per second before the restart")
	popLimit := fs.Duration("populate-limit", 20*time.Minute, "give up if servers and clients are not all connected before the restart within this")
	label := fs.String("edge-label", "", "free text naming the edge under test, copied to the record")
	run := fs.Int("run", 1, "run number, copied to the record")
	_ = fs.Parse(args)
	c := ctl(strings.Fields(*ctlStr))
	if len(c) == 0 || *origin == "" {
		return fmt.Errorf("-ctl and -origin are required")
	}
	o, err := newOut(*outDir, *name)
	if err != nil {
		return err
	}
	raiseNoFile()
	d := newDriver(*origin)
	d.agentMsgs, d.members, d.host = true, *members, *host
	if *srcCount > 0 {
		base := net.ParseIP(*srcBase).To4()
		if base == nil {
			return fmt.Errorf("-src-base %q is not an IPv4 address", *srcBase)
		}
		for i := 0; i < *srcCount; i++ {
			ip := append(net.IP(nil), base...)
			ip[3] += byte(i)
			d.srcAddrs = append(d.srcAddrs, ip)
		}
	}
	dir := "data"
	if *disk == "tmpfs" {
		dir = "tmpfs"
	}
	fsyncKV, err := c.run("fsync", dir)
	if err != nil {
		return err
	}
	rec := map[string]any{"edge": *label, "run": *run, "servers": *n, "members": *members, "clients_per_server": *per, "disk": *disk,
		"origins_recorded": *record, "restart": *mode, "limit_seconds": limit.Seconds(), "src_addrs": *srcCount,
		"fsync_p50_ms": c.one(fsyncKV, "p50_ms"), "fsync_p99_ms": c.one(fsyncKV, "p99_ms"), "fsync_mean_ms": c.one(fsyncKV, "mean_ms")}
	fail := func(stage string, err error) error {
		rec["error"] = stage + ": " + err.Error()
		o.rec("run", rec)
		_, _ = c.run("stop")
		return fmt.Errorf("%s: %w", stage, err)
	}
	rc := "0"
	if *record {
		rc = "1"
	}
	if _, err = c.run("populate", strconv.Itoa(*n), rc); err != nil {
		return fail("populate", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ids := make([]*identity, *n)
	for i := range ids {
		ids[i] = makeIdentity(i)
	}
	var clientsUp atomic.Int64
	wantClients := 0
	for i := range ids {
		wantClients += clientsOf(i, *per)
	}
	tPop := time.Now()
	go func() {
		for _, id := range ids {
			go d.runServer(ctx, id)
			time.Sleep(time.Second / time.Duration(*ramp))
		}
		for i, id := range ids {
			for range clientsOf(i, *per) {
				go d.runClient(ctx, id, &clientsUp)
				time.Sleep(time.Second / time.Duration(*cramp))
			}
		}
	}()
	go func() {
		for t := time.NewTicker(10 * time.Second); ctx.Err() == nil; <-t.C {
			fmt.Fprintf(os.Stderr, "populate: %d of %d servers, %d of %d clients, failures %v\n", d.enrolled.Load(), *n, clientsUp.Load(), wantClients, d.snapshot())
		}
	}()
	if err = waitFor("servers and clients connected before the restart", *popLimit, func() bool {
		return d.enrolled.Load() == int64(*n) && clientsUp.Load() == int64(wantClients)
	}); err != nil {
		rec["enrolled_before"], rec["clients_before"] = d.enrolled.Load(), clientsUp.Load()
		return fail("populate", err)
	}
	rec["populate_seconds"], rec["clients"] = time.Since(tPop).Seconds(), wantClients
	time.Sleep(*rest)

	restart := c.cmd("restart", *mode, dir, rc)
	pipe, err := restart.StdoutPipe()
	if err != nil {
		return err
	}
	restart.Stderr = os.Stderr
	if err = restart.Start(); err != nil {
		return err
	}
	up := make(chan time.Time, 1)
	go func() {
		sc := bufio.NewScanner(pipe)
		for sc.Scan() {
			if strings.TrimSpace(sc.Text()) == "UP" {
				up <- time.Now()
			}
		}
	}()
	var tUp time.Time
	select {
	case tUp = <-up:
	case <-time.After(2 * time.Minute):
		return fail("restart", fmt.Errorf("the edge did not answer /healthz within 2 minutes"))
	}
	go func() { _ = restart.Wait() }()
	d.restartAt.Store(tUp.UnixNano())
	base, errs0, enr0 := d.snapshot(), d.dialErrs.Load(), d.enrollments.Load()
	busy0, tot0 := cpuLine()
	var cpuMax float64
	pb, pt := busy0, tot0
	marks := map[string]float64{}
	var timeline, clientTimeline []int64
	recovered := false
	for tick := 0; ; tick++ {
		got, cl := d.enrolled.Load(), clientsUp.Load()
		el := time.Since(tUp).Seconds()
		if tick%10 == 0 {
			timeline, clientTimeline = append(timeline, got), append(clientTimeline, cl)
			b, t := cpuLine()
			if t > pt {
				cpuMax = max(cpuMax, float64(b-pb)/float64(t-pt))
			}
			pb, pt = b, t
		}
		for _, m := range []struct {
			name string
			frac float64
		}{{"servers_90", 0.9}, {"servers_100", 1}} {
			if _, done := marks[m.name]; !done && float64(got) >= m.frac*float64(*n) {
				marks[m.name] = el
			}
		}
		if _, done := marks["clients_100"]; !done && wantClients > 0 && cl >= int64(wantClients) {
			marks["clients_100"] = el
		}
		if got == int64(*n) && (wantClients == 0 || cl >= int64(wantClients)) {
			recovered = true
			break
		}
		if el > limit.Seconds() {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	busy1, tot1 := cpuLine()
	seconds := time.Since(tUp).Seconds()
	stat, serr := c.run("stat")
	if serr != nil {
		rec["stat_error"] = serr.Error()
	}
	after := d.snapshot()
	diff := map[string]int64{}
	var refused, connectFails int64
	for k, v := range after {
		if dv := v - base[k]; dv > 0 {
			diff[k] = dv
			if strings.HasPrefix(k, "handshake: HTTP") || strings.HasPrefix(k, "handshake: close") {
				refused += dv
			}
			if strings.HasPrefix(k, "connect: ") {
				connectFails += dv
			}
		}
	}
	sec := func(k string) any {
		if v, ok := marks[k]; ok {
			return v
		}
		return "not within limit"
	}
	rec["seconds_to_90pct_servers"], rec["seconds_to_all_servers"] = sec("servers_90"), sec("servers_100")
	if wantClients > 0 {
		rec["seconds_to_all_clients"] = sec("clients_100")
	}
	rec["servers_enrolled_at_end"], rec["clients_connected_at_end"] = d.enrolled.Load(), clientsUp.Load()
	rec["recovered_all"], rec["seconds_watched"] = recovered, seconds
	rec["enrollments_refused"], rec["control_closed_by_edge"], rec["client_connect_failures"] = refused, d.closedByEdge.Load(), connectFails
	rec["failures_by_reason"] = diff
	rec["handshake_dial_failures"], rec["handshakes_completed"] = d.dialErrs.Load()-errs0, d.enrollments.Load()-enr0
	rec["edge_peak_rss_kb"], rec["edge_cpu_seconds"] = c.one(stat, "peak_rss_kb"), c.one(stat, "cpu_seconds")
	rec["edge_peak_fds"], rec["edge_threads_at_end"] = c.one(stat, "peak_fds"), c.one(stat, "threads")
	rec["edge_killed_by_rss_guard"], rec["edge_metrics"] = c.one(stat, "guard_killed"), stat["m"]
	if g, u := c.one(stat, "guard_at_ms"), c.one(stat, "up_at_ms"); g != "" && u != "" {
		gi, _ := strconv.ParseInt(g, 10, 64)
		ui, _ := strconv.ParseInt(u, 10, 64)
		rec["seconds_to_rss_guard_kill"] = float64(gi-ui) / 1000
	}
	rec["updater_rule_90pct_within_120s"] = marks["servers_90"] > 0 && marks["servers_90"] <= 120
	rec["load_machine_cpu_mean"] = float64(busy1-busy0) / float64(max(1, tot1-tot0))
	rec["load_machine_cpu_peak_1s_window"] = cpuMax
	rec["load_driver_cpu_seconds"] = procCPU(os.Getpid())
	rec["servers_timeline_per_second"], rec["clients_timeline_per_second"] = timeline, clientTimeline
	o.rec("run", rec)
	cancel()
	_, _ = c.run("stop")
	return nil
}
