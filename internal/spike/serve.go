package spike

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// daemon is `spike-primary serve`: one primary that keeps the link and
// takes commands from `spike-primary ctl` on a Unix socket.
type daemon struct {
	p        *primary
	ctl      string // the proxy's control port
	out      string // result directory
	mu       sync.Mutex
	autothaw bool
	// reattached counts reattaches, for tests that wait for one.
	reattached int
}

func serveMain(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	dir := fs.String("dir", "/var/lib/aether/spike-primary", "data directory")
	listen := fs.String("listen", "127.0.0.1:7423", "link port; the proxy dials it")
	ctl := fs.String("ctl", "127.0.0.1:7424", "the proxy's control port")
	sock := fs.String("sock", "/var/lib/aether/spike-primary/ctl.sock", "command socket")
	out := fs.String("out", "/var/lib/aether/spike-out", "result directory")
	_ = fs.Parse(args)
	p, err := newPrimary(*dir, *listen)
	if err != nil {
		return err
	}
	d := &daemon{p: p, ctl: *ctl, out: *out, autothaw: true}
	p.mu.Lock()
	p.onUp = d.linkUp
	p.mu.Unlock()
	_ = os.Remove(*sock)
	l, err := net.Listen("unix", *sock)
	if err != nil {
		return err
	}
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go d.serveCtl(c)
	}
}

// linkUp is the reattach of the plan ("Reattaching"), steps 1 to 3: the
// host presents its VMs, the primary stops the VMs of ended generations,
// holds those it does not know, and tells the host to thaw.
func (d *daemon) linkUp() {
	d.mu.Lock()
	auto := d.autothaw
	d.mu.Unlock()
	if !auto {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	f, err := os.OpenFile(filepath.Join(d.p.dir, "reattach.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		slog.Error("spike-primary: reattach log", "error", err)
		return
	}
	defer func() { _ = f.Close() }()
	if err := d.reattach(ctx, stampWriter{f}); err != nil {
		slog.Error("spike-primary: reattach", "error", err)
	}
}

func (d *daemon) reattach(ctx context.Context, w io.Writer) error {
	_, list, _, err := d.p.Do(ctx, "", "list", callOpts{})
	if err != nil {
		return err
	}
	for _, v := range list.VMs {
		switch {
		case !d.p.knows(v.Key):
			_, res, _, err := d.p.Do(ctx, v.Key, "hold", callOpts{})
			fmt.Fprintf(w, "reattach: %s is not the primary's: hold: %s %s %v\n", v.Key, res.Status, res.Err, err)
		case d.p.isEnded(v.Key) && v.State != nil && v.State.Active:
			_, res, _, err := d.p.Do(ctx, v.Key, "stop", callOpts{})
			fmt.Fprintf(w, "reattach: %s's generation %d ended: stop: %s %s %v\n", v.Key, v.Gen, res.Status, res.Err, err)
		}
	}
	_, res, _, err := d.p.Do(ctx, "", "thaw-group", callOpts{})
	fmt.Fprintf(w, "reattach: thaw-group: %s %s %v\n", res.Status, res.Err, err)
	d.mu.Lock()
	d.reattached++
	d.mu.Unlock()
	return err
}

type ctlRequest struct {
	Args []string `json:"args"`
}

func (d *daemon) serveCtl(c net.Conn) {
	defer func() { _ = c.Close() }()
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return
	}
	var req ctlRequest
	if err = json.Unmarshal(line, &req); err != nil || len(req.Args) == 0 {
		fmt.Fprintln(c, "error: bad request")
		return
	}
	if err = d.command(context.Background(), c, req.Args); err != nil {
		fmt.Fprintln(c, "error:", err)
	}
}

func printJSON(w io.Writer, v any) {
	data, _ := json.Marshal(v)
	fmt.Fprintln(w, string(data))
}

func vmSpec(key string, memMiB int64, cpus float64, home bool) *runtime.Spec {
	s := benchSpec(key)
	if memMiB > 0 {
		s.MemoryLimitBytes = memMiB << 20
	}
	if cpus > 0 {
		s.CPULimit = cpus
	}
	if home {
		s.Mounts = append(s.Mounts, runtime.Mount{HostPath: "/var/lib/aether/spike-host/home-placeholder", ContainerPath: "/root"})
	}
	return s
}

func (d *daemon) command(ctx context.Context, w io.Writer, args []string) error {
	if args[0] == "b3" {
		return d.b3(ctx, w, args[1:])
	}
	if strings.HasPrefix(args[0], "b6") || strings.HasPrefix(args[0], "b5") || strings.HasPrefix(args[0], "home") {
		return d.homeCommand(ctx, w, args[0], args[1:])
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(w)
	mem := fs.Int64("mem", 0, "VM memory, MiB")
	cpus := fs.Float64("cpus", 0, "VM CPUs")
	home := fs.Bool("remote-home", false, "serve the VM's home from the primary")
	localHome := fs.Bool("local-home", false, "give the VM a home served on the host, as today")
	kill := fs.Float64("kill-after", 0, "ms: the host agent kills itself mid-call")
	cutAfter := fs.Float64("cut-after", 0, "ms: cut the link after sending")
	cutFor := fs.Float64("cut-for", 3000, "ms the cut lasts")
	watch := fs.Bool("watch", false, "sample the record during the call")
	noRetry := fs.Bool("no-retry", false, "do not send an unknown call again")
	timeout := fs.Duration("timeout", 10*time.Minute, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	rest := fs.Args()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	need := func(n int) error {
		if len(rest) < n {
			return fmt.Errorf("%s needs %d arguments", args[0], n)
		}
		return nil
	}
	switch args[0] {
	case "call":
		if err := need(2); err != nil {
			return err
		}
		o := callOpts{remoteHome: *home, killAfter: *kill, watch: *watch, ctl: d.ctl, noRetry: *noRetry,
			cutAfter: time.Duration(*cutAfter * float64(time.Millisecond)), cutFor: time.Duration(*cutFor * float64(time.Millisecond))}
		if rest[1] == "create" {
			o.spec = vmSpec(rest[0], *mem, *cpus, *home)
		}
		c, res, attempts, err := d.p.Do(ctx, rest[0], rest[1], o)
		printJSON(w, map[string]any{"call": c, "result": res, "attempts": attempts, "error": errString(err)})
		return nil
	case "list", "thaw-group", "freeze-group":
		_, res, attempts, err := d.p.Do(ctx, "", args[0], callOpts{})
		printJSON(w, map[string]any{"result": res, "attempts": attempts, "error": errString(err)})
		return nil
	case "launch":
		if err := need(1); err != nil {
			return err
		}
		l, err := d.launchHome(ctx, rest[0], *mem, *cpus, *home || *localHome, *home)
		printJSON(w, map[string]any{"launch": l, "error": errString(err)})
		return nil
	case "destroy":
		if err := need(1); err != nil {
			return err
		}
		d.p.closeTunnel(rest[0])
		_, res, _, err := d.p.Do(ctx, rest[0], "destroy", callOpts{})
		printJSON(w, map[string]any{"result": res, "error": errString(err)})
		return nil
	case "exec":
		if err := need(2); err != nil {
			return err
		}
		out, code, err := d.exec(ctx, rest[0], strings.Join(rest[1:], " "))
		_, _ = w.Write(out)
		fmt.Fprintf(w, "exit %d %s\n", code, errString(err))
		return nil
	case "ping":
		if err := need(1); err != nil {
			return err
		}
		took, err := d.ping(ctx, rest[0], 3*time.Second)
		printJSON(w, map[string]any{"vm": rest[0], "ms": ms(took), "error": errString(err)})
		return nil
	case "autothaw":
		if err := need(1); err != nil {
			return err
		}
		d.mu.Lock()
		d.autothaw = rest[0] == "on"
		d.mu.Unlock()
		fmt.Fprintln(w, "autothaw", rest[0])
		return nil
	case "reattach":
		return d.reattach(ctx, w)
	case "end":
		if err := need(1); err != nil {
			return err
		}
		return d.p.End(rest[0])
	case "b3":
		return d.b3(ctx, w, rest)
	case "hold":
		if err := need(2); err != nil {
			return err
		}
		secs, _ := strconv.Atoi(rest[1])
		return d.hold(ctx, w, rest[0], time.Duration(secs)*time.Second)
	case "link-rtt":
		took, err := d.p.Ping(ctx)
		printJSON(w, map[string]any{"ms": ms(took), "error": errString(err)})
		return nil
	}
	return d.command2(ctx, w, args[0], rest, *home)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// launch creates and boots a VM and waits for its helper to answer.
func (d *daemon) launch(ctx context.Context, key string, mem int64, cpus float64, home bool) (map[string]any, error) {
	return d.launchHome(ctx, key, mem, cpus, home, home)
}

func (d *daemon) launchHome(ctx context.Context, key string, mem int64, cpus float64, home, remote bool) (map[string]any, error) {
	start := time.Now()
	_, res, _, err := d.p.Do(ctx, key, "create", callOpts{spec: vmSpec(key, mem, cpus, home), remoteHome: remote})
	if err == nil && res.Status != StatusDone {
		err = fmt.Errorf("create: %s: %s", res.Status, res.Err)
	}
	if err != nil {
		return nil, err
	}
	_, res, _, err = d.p.Do(ctx, key, "boot", callOpts{})
	if err == nil && res.Status != StatusDone {
		err = fmt.Errorf("boot: %s: %s", res.Status, res.Err)
	}
	if err != nil {
		return nil, err
	}
	if _, err = d.ping(ctx, key, 30*time.Second); err != nil {
		return nil, err
	}
	return map[string]any{"vm": key, "ms": ms(time.Since(start))}, nil
}

func (d *daemon) client(key string) (*guest.Client, error) {
	path, err := d.p.Tunnel(key)
	if err != nil {
		return nil, err
	}
	return guest.Dial(path)
}

func (d *daemon) ping(ctx context.Context, key string, timeout time.Duration) (time.Duration, error) {
	c, err := d.client(key)
	if err != nil {
		return 0, err
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	_, err = c.Ping(ctx)
	return time.Since(start), err
}

// exec runs script with sh -c in key's VM and returns its output.
func (d *daemon) exec(ctx context.Context, key, script string) ([]byte, int, error) {
	c, err := d.client(key)
	if err != nil {
		return nil, -1, err
	}
	defer func() { _ = c.Close() }()
	return runScript(ctx, c, script)
}

// runScript runs script with sh -c on c's VM and returns its output.
func runScript(ctx context.Context, c *guest.Client, script string) ([]byte, int, error) {
	p, err := c.Spawn(ctx, guest.ProcessSpec{ID: "exec-" + newID(), Argv: []string{"/bin/sh", "-c", script}, Env: benchEnv, Lossless: true})
	if err != nil {
		return nil, -1, err
	}
	att := p.Attach(true)
	defer func() { _ = att.Close() }()
	var out []byte
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, r := range []io.Reader{att.Stdout(), att.Stderr()} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, _ := io.ReadAll(r)
			mu.Lock()
			out = append(out, b...)
			mu.Unlock()
		}()
	}
	code, err := p.Wait(ctx)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	mu.Lock()
	defer mu.Unlock()
	return out, code, err
}

// hold keeps key's VM busy through the tunnel for d: a key typed into cat
// on a terminal every 100 ms, each echo timed. It is the primary holding a
// VM awake.
func (d *daemon) hold(ctx context.Context, w io.Writer, key string, length time.Duration) error {
	c, err := d.client(key)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	p, att, r, err := terminal(ctx, c, "exec cat", false, true)
	if err != nil {
		return err
	}
	defer func() {
		_ = p.Signal(context.Background(), syscall.SIGKILL)
		_ = att.Close()
	}()
	var times []float64
	var worst float64
	misses := 0
	end := time.Now().Add(length)
	for i := 0; time.Now().Before(end); i++ {
		key := byte('a' + i%26)
		start := time.Now()
		got := make(chan error, 1)
		go func() {
			if _, err := att.Stdin().Write([]byte{key}); err != nil {
				got <- err
				return
			}
			b, err := r.ReadByte()
			if err == nil && b != key {
				err = fmt.Errorf("typed %q, read %q", key, b)
			}
			got <- err
		}()
		select {
		case err = <-got:
		case <-time.After(10 * time.Second):
			err = errors.New("no echo in 10 s")
		}
		took := ms(time.Since(start))
		if err != nil {
			misses++
			fmt.Fprintf(w, "%s echo error after %.0f ms: %v\n", time.Now().UTC().Format(time.RFC3339Nano), took, err)
			return fmt.Errorf("hold ended: %w", err)
		}
		times = append(times, took)
		worst = max(worst, took)
		time.Sleep(100 * time.Millisecond)
	}
	printJSON(w, map[string]any{"vm": key, "echoes": dist(times), "worst_ms": worst, "misses": misses})
	return nil
}

// stampWriter puts the time before each write, one line each.
type stampWriter struct{ w io.Writer }

func (s stampWriter) Write(b []byte) (int, error) {
	_, err := fmt.Fprintf(s.w, "%s %s", time.Now().UTC().Format("15:04:05.000"), b)
	return len(b), err
}
