package spike

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

const (
	benchImage = "docker.io/library/ubuntu:24.04"
	bulkBytes  = 100 << 20
)

var benchEnv = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "TERM=xterm", "HOME=/root"}

func benchSpec(key string) *runtime.Spec {
	return &runtime.Spec{
		Image: benchImage, CreationKey: key, TTY: true,
		Command:  []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env:      map[string]string{"AETHER_RUN_ID": key, "HOME": "/root"},
		CPULimit: 2, MemoryLimitBytes: 1 << 30, PidsLimit: 512,
	}
}

// machine is where the bench's VMs run: the engine in this process, or the
// host across the link.
type machine interface {
	// op runs one engine operation and returns its step log and how long
	// the engine took by its own machine's clock.
	op(ctx context.Context, key, op string, spec *runtime.Spec) (steps []Step, engineMS float64, err error)
	// vsock is the socket guest.Dial takes for key's VM.
	vsock(key string) (string, error)
	forget(key string)
}

type localMachine struct {
	eng     *vm.Spike
	capture *stepCapture
}

func (m localMachine) op(_ context.Context, key, op string, spec *runtime.Spec) ([]Step, float64, error) {
	start := time.Now()
	steps, err := engineOp(m.eng, m.capture, Call{OpID: newID(), VM: key, Op: op, Spec: spec})
	return steps, ms(time.Since(start)), err
}
func (m localMachine) vsock(key string) (string, error) { return m.eng.VsockPath(key), nil }
func (m localMachine) forget(string)                    {}

type remoteMachine struct{ p *primary }

func (m remoteMachine) op(ctx context.Context, key, op string, spec *runtime.Spec) ([]Step, float64, error) {
	_, res, err := m.p.Call(ctx, key, 1, op, spec)
	if err == nil && res.Status != StatusDone {
		err = fmt.Errorf("%s %s: %s: %s", op, key, res.Status, res.Err)
	}
	return res.Steps, res.HostMS, err
}
func (m remoteMachine) vsock(key string) (string, error) { return m.p.Tunnel(key) }
func (m remoteMachine) forget(key string)                { m.p.closeTunnel(key) }

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Launch is one launch as the bench defines it: create, boot (to the main
// process started), the first answer of the guest's helper to this process,
// and one command run to its exit.
type Launch struct {
	Key string `json:"key"`
	// CreateMS and BootMS are what the caller waited; the engine figures
	// are the engine's own time on its machine, whose steps follow.
	CreateMS       float64 `json:"create_ms"`
	CreateEngineMS float64 `json:"create_engine_ms"`
	CreateSteps    []Step  `json:"create_steps"`
	BootMS         float64 `json:"boot_ms"`
	BootEngineMS   float64 `json:"boot_engine_ms"`
	BootSteps      []Step  `json:"boot_steps"`
	PingMS         float64 `json:"first_ping_ms"`
	ExecMS         float64 `json:"exec_true_ms"`
	TotalMS        float64 `json:"total_ms"`
	// StepTotalMS is the engine's two step logs added: the "local step
	// total" the owner's threshold names.
	StepTotalMS float64 `json:"step_total_ms"`
}

func launch(ctx context.Context, m machine, key string) (Launch, *guest.Client, error) {
	l := Launch{Key: key}
	begin := time.Now()
	var err error
	if l.CreateSteps, l.CreateEngineMS, err = m.op(ctx, key, "create", benchSpec(key)); err != nil {
		return l, nil, err
	}
	l.CreateMS = ms(time.Since(begin))
	start := time.Now()
	if l.BootSteps, l.BootEngineMS, err = m.op(ctx, key, "boot", nil); err != nil {
		return l, nil, err
	}
	l.BootMS = ms(time.Since(start))
	path, err := m.vsock(key)
	if err != nil {
		return l, nil, err
	}
	start = time.Now()
	c, err := guest.Dial(path)
	if err != nil {
		return l, nil, err
	}
	if _, err = c.Ping(ctx); err != nil {
		return l, c, err
	}
	l.PingMS = ms(time.Since(start))
	start = time.Now()
	p, err := c.Spawn(ctx, guest.ProcessSpec{ID: "true-" + newID(), Argv: []string{"/bin/true"}, Env: benchEnv})
	if err != nil {
		return l, c, err
	}
	if code, err := p.Wait(ctx); err != nil || code != 0 {
		return l, c, fmt.Errorf("true exited %d: %w", code, err)
	}
	l.ExecMS = ms(time.Since(start))
	l.TotalMS = ms(time.Since(begin))
	for _, steps := range [][]Step{l.CreateSteps, l.BootSteps} {
		for _, s := range steps {
			if s.Name == "total" {
				l.StepTotalMS += s.MS
			}
		}
	}
	return l, c, nil
}

// terminal starts script on a new terminal in raw mode. With ready it
// returns once the script's prelude printed READY.
func terminal(ctx context.Context, c *guest.Client, script string, lossless, ready bool) (*guest.Process, *guest.Attachment, *bufio.Reader, error) {
	prelude := "stty raw -echo; "
	if ready {
		prelude += "printf READY; "
	}
	p, err := c.Spawn(ctx, guest.ProcessSpec{
		ID: "term-" + newID(), Argv: []string{"/bin/sh", "-c", prelude + script},
		Env: benchEnv, TTY: &guest.Size{Cols: 80, Rows: 24}, Lossless: lossless,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	att := p.Attach(true)
	r := bufio.NewReaderSize(att.Stdout(), 1<<20)
	go func() { _, _ = io.Copy(io.Discard, att.Stderr()) }()
	seen := ""
	for ready && !strings.HasSuffix(seen, "READY") {
		b, err := r.ReadByte()
		if err != nil || len(seen) > 64 {
			_ = att.Close()
			return nil, nil, nil, fmt.Errorf("terminal never got ready (%q): %v", seen, err)
		}
		seen += string(b)
	}
	return p, att, r, nil
}

// echo types n keys into cat on a raw terminal, one at a time, and times
// each from the write to the byte coming back.
func echo(ctx context.Context, c *guest.Client, n int) (Dist, error) {
	p, att, r, err := terminal(ctx, c, "exec cat", false, true)
	if err != nil {
		return Dist{}, err
	}
	defer func() {
		_ = p.Signal(context.Background(), syscall.SIGKILL)
		_ = att.Close()
	}()
	stop := context.AfterFunc(ctx, func() { _ = att.Close() })
	defer stop()
	times := make([]float64, 0, n)
	for i := range n + 20 {
		key := byte('a' + i%26)
		start := time.Now()
		if _, err = att.Stdin().Write([]byte{key}); err != nil {
			return Dist{}, err
		}
		got, err := r.ReadByte()
		if err != nil {
			return Dist{}, err
		}
		if got != key {
			return Dist{}, fmt.Errorf("key %d: typed %q, read %q", i, key, got)
		}
		// The first 20 warm the path up.
		if i >= 20 {
			times = append(times, ms(time.Since(start)))
		}
	}
	return dist(times), nil
}

type Bulk struct {
	Lossless bool    `json:"lossless"`
	Sent     int64   `json:"bytes_written_by_the_process"`
	Received int64   `json:"bytes_received"`
	Seconds  float64 `json:"seconds"`
	MiBps    float64 `json:"mib_per_s"`
}

// bulk has a process write 100 MiB to its terminal and reads it all, timed
// from before the process is started to the end of its output.
// Lossless holds the process while its unread output fills the helper's
// window; without it the helper drops the oldest bytes, as it does for a
// session's own terminal.
func bulk(ctx context.Context, c *guest.Client, lossless bool) (Bulk, error) {
	start := time.Now()
	p, att, r, err := terminal(ctx, c, "yes | head -c "+strconv.Itoa(bulkBytes), lossless, false)
	if err != nil {
		return Bulk{}, err
	}
	defer func() { _ = att.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = att.Close() })
	defer stop()
	n, err := io.Copy(io.Discard, r)
	took := time.Since(start)
	if err != nil && !errors.Is(err, io.ErrClosedPipe) {
		return Bulk{}, err
	}
	if ctx.Err() != nil {
		return Bulk{}, fmt.Errorf("bulk output: %d bytes after %s: %w", n, took, ctx.Err())
	}
	if code, err := p.Wait(ctx); err != nil || code != 0 {
		return Bulk{}, fmt.Errorf("bulk writer exited %d: %w", code, err)
	}
	return Bulk{Lossless: lossless, Sent: bulkBytes, Received: n, Seconds: took.Seconds(), MiBps: float64(n) / (1 << 20) / took.Seconds()}, nil
}

// Round is every figure at one link setting.
type Round struct {
	Where        string   `json:"where"` // local, remote
	DelayEachWay float64  `json:"added_delay_each_way_ms"`
	LinkRTT      *Dist    `json:"link_round_trip,omitempty"`
	Launches     []Launch `json:"launches"`
	Echo         Dist     `json:"echo"`
	BulkLossless Bulk     `json:"bulk_lossless"`
	BulkLossy    Bulk     `json:"bulk_lossy"`
	Errors       []string `json:"errors,omitempty"`
}

func round(ctx context.Context, m machine, where string, launches, keys int) Round {
	r := Round{Where: where}
	fail := func(what string, err error) {
		slog.Error("bench: "+what, "error", err)
		r.Errors = append(r.Errors, what+": "+err.Error())
	}
	for i := range launches {
		key := "spike-" + newID()
		opCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		l, c, err := launch(opCtx, m, key)
		if err != nil {
			fail("launch", err)
		} else {
			r.Launches = append(r.Launches, l)
			slog.Info("bench: launch", "where", where, "total_ms", l.TotalMS, "step_total_ms", l.StepTotalMS)
		}
		// The last VM takes the terminal measurements.
		if err == nil && i == launches-1 {
			if r.Echo, err = echo(opCtx, c, keys); err != nil {
				fail("echo", err)
			}
			if r.BulkLossless, err = bulk(opCtx, c, true); err != nil {
				fail("bulk lossless", err)
			}
			if r.BulkLossy, err = bulk(opCtx, c, false); err != nil {
				fail("bulk lossy", err)
			}
			slog.Info("bench: terminal", "where", where, "echo_p50_ms", r.Echo.P50, "echo_p99_ms", r.Echo.P99, "bulk_mib_s", r.BulkLossless.MiBps)
		}
		if c != nil {
			_ = c.Close()
		}
		m.forget(key)
		if _, _, err := m.op(opCtx, key, "destroy", nil); err != nil {
			fail("destroy", err)
		}
		cancel()
	}
	return r
}

func benchLocalMain(args []string) error {
	fs := flag.NewFlagSet("bench-local", flag.ExitOnError)
	dir := fs.String("dir", "/var/lib/aether/spike-local", "data directory; VMs go under <dir>/vm")
	kernel := fs.String("kernel", "", "guest kernel")
	server := fs.String("server", "", "aether-server built from this tree")
	launches := fs.Int("launches", 6, "launches; the first also fetches the image")
	keys := fs.Int("keys", 1000, "keystrokes")
	out := fs.String("out", "bench-local.json", "result file")
	_ = fs.Parse(args)
	capture := installStepCapture()
	eng, err := vm.NewSpike(*dir, *kernel, *server)
	if err != nil {
		return err
	}
	r := round(context.Background(), localMachine{eng, capture}, "local", *launches, *keys)
	return writeJSON(*out, []Round{r})
}

func benchRemoteMain(args []string) error {
	fs := flag.NewFlagSet("bench-remote", flag.ExitOnError)
	dir := fs.String("dir", "/var/lib/aether/spike-primary", "data directory")
	listen := fs.String("listen", "127.0.0.1:7423", "link port; the proxy dials it")
	ctl := fs.String("ctl", "127.0.0.1:7424", "the proxy's control port")
	delays := fs.String("delays", "0,5,20,50", "added delay each way, ms, one round each")
	launches := fs.Int("launches", 6, "launches per round")
	keys := fs.Int("keys", 1000, "keystrokes per round")
	out := fs.String("out", "bench-remote.json", "result file")
	_ = fs.Parse(args)
	p, err := newPrimary(*dir, *listen)
	if err != nil {
		return err
	}
	ctx := context.Background()
	var rounds []Round
	for _, text := range strings.Split(*delays, ",") {
		delay, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return err
		}
		if _, err = ProxyCtl(*ctl, "delay "+text); err != nil {
			return err
		}
		waitCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		_, err = p.link(waitCtx)
		cancel()
		if err != nil {
			return err
		}
		var pings []float64
		for range 50 {
			d, err := p.Ping(ctx)
			if err != nil {
				return err
			}
			pings = append(pings, ms(d))
		}
		rtt := dist(pings)
		slog.Info("bench: link", "delay_each_way_ms", delay, "rtt_p50_ms", rtt.P50)
		r := round(ctx, remoteMachine{p}, "remote", *launches, *keys)
		r.DelayEachWay, r.LinkRTT = delay, &rtt
		rounds = append(rounds, r)
		if err = writeJSON(*out, rounds); err != nil {
			return err
		}
	}
	_, err = ProxyCtl(*ctl, "delay 0")
	return err
}
