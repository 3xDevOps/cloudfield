//go:build edgescale

package main

import (
	"context"
	"flag"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// procCPU is a process's user plus system CPU seconds from /proc/<pid>/stat
// (fields 14 and 15, in 100 Hz ticks), read from outside so an edge that no
// longer answers can still be measured.
func procCPU(pid int) float64 {
	s := readFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if i := strings.LastIndex(s, ")"); i >= 0 {
		f := strings.Fields(s[i+1:])
		if len(f) > 13 {
			u, _ := strconv.ParseFloat(f[11], 64)
			k, _ := strconv.ParseFloat(f[12], 64)
			return (u + k) / 100
		}
	}
	return 0
}

func procFDs(pid int) int {
	e, _ := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/fd")
	return len(e)
}

// cmdStorm: how long n servers with the agent's real backoff take to be
// enrolled again after the edge restarts, and the CPU the edge burns. A run
// that does not finish within -limit is recorded as not recovered, with what
// the edge held then; the edge is then sent SIGQUIT so its log ends with a
// goroutine dump.
func cmdStorm(args []string) error {
	fs := flag.NewFlagSet("storm", flag.ExitOnError)
	var c common
	c.register(fs)
	n := fs.Int("n", 1000, "servers")
	down := fs.Duration("down", 2*time.Second, "how long the edge stays down")
	mode := fs.String("mode", "drain", "drain: SIGTERM, the edge sends drain; kill: SIGKILL, no drain")
	rest := fs.Duration("rest", 62*time.Second, "enrolled time before each restart; 60 s or more resets the agent's backoff")
	ramp := fs.Int("ramp", 200, "servers started per second for the first enrollment, which is not the measurement")
	limit := fs.Duration("limit", 3*time.Minute, "give up on a restart after this long")
	guard := fs.Uint64("rss-guard", 3<<30, "give up when the edge's RSS passes this many bytes")
	name := fs.String("name", "storm", "output name")
	agentMsgs := fs.Bool("agent-msgs", false, "after ready, send the owner report and directory the real agent sends at every session")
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
	defer func() { _ = p.cmd.Process.Kill() }()
	listen := p.addr
	ids, err := seed(dir, 0, *n, false)
	if err != nil {
		return err
	}
	d := newDriver(p.origin)
	d.agentMsgs = *agentMsgs
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tFirst := time.Now()
	for _, id := range ids {
		go d.runServer(ctx, id)
		time.Sleep(time.Second / time.Duration(*ramp))
	}
	all := func() bool { return d.enrolled.Load() == int64(*n) }
	if err = waitFor("first enrollment", 5*time.Minute, all); err != nil {
		st := procStatus(p.cmd.Process.Pid)
		o.rec("storm-first", map[string]any{"servers": *n, "ramp_per_second": *ramp, "recovered": false, "enrolled": d.enrolled.Load(),
			"edge_status": st, "edge_fds": procFDs(p.cmd.Process.Pid)})
		return err
	}
	o.rec("storm-first", map[string]any{"servers": *n, "ramp_per_second": *ramp, "recovered": true, "seconds": time.Since(tFirst).Seconds(),
		"failed_dials": d.dialErrs.Load(), "edge_cpu_seconds": procCPU(p.cmd.Process.Pid)})
	for run := 1; run <= c.runs; run++ {
		time.Sleep(*rest)
		errs0, enr0 := d.dialErrs.Load(), d.enrollments.Load()
		sig := syscall.SIGTERM
		if *mode == "kill" {
			sig = syscall.SIGKILL
		}
		tStop := time.Now()
		p.Stop(sig)
		stopped := time.Since(tStop)
		time.Sleep(*down)
		if p, err = c.startEdge(dir, *name, listen); err != nil {
			return err
		}
		pid := p.cmd.Process.Pid
		tUp := time.Now()
		marks := map[string]float64{}
		var timeline []int64
		var peakRSS, peakThreads uint64
		peakFDs := 0
		recovered := true
		var got int64
		for tick := 0; ; tick++ {
			got = d.enrolled.Load()
			if tick%10 == 0 {
				timeline = append(timeline, got)
				st := procStatus(pid)
				peakRSS, peakThreads, peakFDs = max(peakRSS, st["VmRSS"]), max(peakThreads, st["Threads"]), max(peakFDs, procFDs(pid))
			}
			for _, m := range []struct {
				name string
				frac float64
			}{{"p50", 0.5}, {"p90", 0.9}, {"p99", 0.99}, {"all", 1}} {
				if _, done := marks[m.name]; !done && float64(got) >= m.frac*float64(*n) {
					marks[m.name] = time.Since(tUp).Seconds()
				}
			}
			if got == int64(*n) {
				break
			}
			if time.Since(tUp) > *limit || peakRSS > *guard {
				recovered = false
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		st := procStatus(pid)
		o.rec("storm", map[string]any{"run": run, "servers": *n, "mode": *mode, "down_seconds": down.Seconds(), "stop_took_seconds": stopped.Seconds(),
			"tls": c.tls, "record": c.record, "agent_msgs": *agentMsgs, "driver_cpu_seconds": procCPU(os.Getpid()), "edge_gomaxprocs": c.procs, "edge_cpus": c.cpus, "data_root": c.dataRoot,
			"recovered": recovered, "enrolled_at_end": got, "seconds_watched": time.Since(tUp).Seconds(),
			"seconds_from_listening": marks, "seconds_from_stop_to_end": time.Since(tStop).Seconds(),
			"edge_cpu_seconds_since_start": procCPU(pid), "edge_status_at_end": st,
			"edge_peak_rss_bytes": peakRSS, "edge_peak_threads": peakThreads, "edge_peak_fds": peakFDs,
			"failed_dials": d.dialErrs.Load() - errs0, "enrollments": d.enrollments.Load() - enr0,
			"enrolled_every_second": timeline, "loadavg": firstLine("/proc/loadavg")})
		if !recovered {
			cancel()
			p.Stop(syscall.SIGQUIT)
			return nil
		}
	}
	cancel()
	p.Stop(syscall.SIGTERM)
	return nil
}
