//go:build edgescale

package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func init() { commands["real"] = cmdReal }

func procStatus(pid int) map[string]uint64 {
	out := map[string]uint64{}
	for _, line := range strings.Split(readFile("/proc/"+strconv.Itoa(pid)+"/status"), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch k {
		case "VmRSS", "RssAnon", "VmHWM":
			n, _ := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), 10, 64)
			out[k] = n << 10
		case "Threads":
			n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			out[k] = n
		}
	}
	return out
}

// cmdReal: the idle-server memory of the unmodified `aether-edge serve`
// binary in development mode, read from /proc/<pid>/status, as a check on
// the harness's own edge child.
func cmdReal(args []string) error {
	fs := flag.NewFlagSet("real", flag.ExitOnError)
	outDir := fs.String("out", "out", "directory for raw output")
	bin := fs.String("bin", "/tmp/edgescale-bin/aether-edge", "aether-edge binary built from this tree")
	steps := fs.String("steps", "1000,5000,10000", "numbers of servers, ascending")
	settle := fs.Duration("settle", 25*time.Second, "wait at each step before reading")
	root := fs.String("data-root", "/dev/shm", "parent of the edge data directory")
	_ = fs.Parse(args)
	o, err := newOut(*outDir, "real")
	if err != nil {
		return err
	}
	raiseNoFile()
	dir, err := os.MkdirTemp(*root, "edgescale-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ports := make([]string, 2)
	for i := range ports {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		_, ports[i], _ = net.SplitHostPort(ln.Addr().String())
		_ = ln.Close()
	}
	cmd := exec.Command(*bin, "serve", "--dev-listen", "127.0.0.1:"+ports[0], "--metrics-listen", "127.0.0.1:"+ports[1],
		"--signin-origin", "http://localhost:"+ports[0], "--relay-origin", "http://127.0.0.1:"+ports[0],
		"--data", dir, "--github-client-id", "edgescale")
	cmd.Env = append(os.Environ(), "AETHER_EDGE_GITHUB_CLIENT_SECRET=unused")
	logf, err := os.Create(filepath.Join(logDir(), "real.edge.log"))
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd.Stdout, cmd.Stderr = logf, logf
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_ = cmd.Wait()
	}()
	if err = waitFor("aether-edge serve to answer /healthz", 20*time.Second, func() bool {
		resp, err := http.Get("http://127.0.0.1:" + ports[1] + "/healthz")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}); err != nil {
		return fmt.Errorf("%w; see %s", err, logf.Name())
	}
	ns := ints(*steps)
	ids, err := seed(dir, 0, ns[len(ns)-1], false)
	if err != nil {
		return err
	}
	time.Sleep(3 * time.Second)
	pid := cmd.Process.Pid
	base := procStatus(pid)
	o.rec("real", map[string]any{"servers": 0, "status": base})
	d := newDriver("http://127.0.0.1:" + ports[0])
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prev := 0
	for _, n := range ns {
		if err = d.enrollAll(ctx, ids[prev:n], 64); err != nil {
			return err
		}
		prev = n
		time.Sleep(*settle)
		st := procStatus(pid)
		o.rec("real", map[string]any{"servers": n, "status": st,
			"rss_bytes_per_server": per(st["VmRSS"], base["VmRSS"], n), "rss_anon_bytes_per_server": per(st["RssAnon"], base["RssAnon"], n)})
	}
	return nil
}
