package spike

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

const (
	beatEvery = 2 * time.Second
	grace     = 30 * time.Second
)

// hostOps are calls about the host, not one VM's lifecycle: they skip the
// generation check.
var hostOps = map[string]bool{"list": true, "thaw-group": true, "freeze-group": true, "need": true, "unneed": true, "state": true, "hold": true, "release": true}

// journalLine is one line of the host's journal: a call when it arrives,
// before the host acts, and again with its result.
type journalLine struct {
	At     string  `json:"at"`
	Phase  string  `json:"phase"` // begin, end
	Call   Call    `json:"call"`
	Result *Result `json:"result,omitempty"`
}

type hostOp struct {
	done chan struct{}
	res  Result
}

type vmSeq struct{ gen, seq int64 }

type host struct {
	eng     *vm.Spike
	git     *gitengine.Engine
	capture *stepCapture
	dir     string

	mu      sync.Mutex
	journal *os.File
	ops     map[string]*hostOp
	vms     map[string]vmSeq
	needs   map[string]bool
	conn    ssh.Conn
	homes   map[string]net.Listener
}

// HostMain is cmd/spike-host.
func HostMain(args []string) error {
	if len(args) > 0 && args[0] == "freeze-group" {
		return FreezeGroupMain(args[1:])
	}
	if len(args) > 0 && args[0] == "probe" {
		return probeMain(args[1:])
	}
	fs := flag.NewFlagSet("spike-host", flag.ExitOnError)
	dir := fs.String("dir", "/var/lib/aether/spike-host", "data directory; VMs go under <dir>/vm")
	kernel := fs.String("kernel", "", "guest kernel")
	server := fs.String("server", "", "aether-server built from this tree (monitor and helper)")
	primary := fs.String("primary", "", "address of the primary's link port (the fault proxy)")
	keyPath := fs.String("key", "", "this host's key; made when missing (default <dir>/host_key)")
	primaryKey := fs.String("primary-key", "", "the primary's public host key, pinned (default <dir>/primary_key.pub)")
	brake := fs.Bool("brake", true, "run the host's memory brake")
	_ = fs.Parse(args)
	if err := os.MkdirAll(filepath.Join(*dir, "home-placeholder"), 0o755); err != nil {
		return err
	}
	if *keyPath == "" {
		*keyPath = filepath.Join(*dir, "host_key")
	}
	if *primaryKey == "" {
		*primaryKey = filepath.Join(*dir, "primary_key.pub")
	}
	signer, err := loadOrMakeKey(*keyPath)
	if err != nil {
		return err
	}
	if *primary == "" {
		fmt.Printf("host key: %s", ssh.MarshalAuthorizedKey(signer.PublicKey()))
		return nil
	}
	pinned, err := readPublicKey(*primaryKey)
	if err != nil {
		return err
	}
	capture := installStepCapture()
	eng, git, err := vm.NewSpikeGit(*dir, *kernel, *server)
	if err != nil {
		return err
	}
	h := &host{eng: eng, git: git, capture: capture, dir: *dir, ops: map[string]*hostOp{}, vms: map[string]vmSeq{}, needs: map[string]bool{}, homes: map[string]net.Listener{}}
	if err = h.openJournal(); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err = installTimer(*dir, self); err != nil {
		return fmt.Errorf("install the freeze timer: %w", err)
	}
	// The plan: after a restart the agent starts with the group frozen
	// until the primary says otherwise.
	if keys, _ := eng.Keys(); len(keys) > 0 {
		if err := guardGroup(*dir, "agent-start", false, 0); err != nil {
			slog.Warn("spike-host: freeze the group at start", "error", err)
		}
		for _, key := range keys {
			if eng.RemoteHome(key) {
				if err := h.listenHome(key); err != nil {
					slog.Warn("spike-host: home socket", "vm", key, "error", err)
				}
			}
		}
	}
	if *brake {
		go h.brake(context.Background())
	}
	cfg := &ssh.ClientConfig{
		User: linkUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(pinned), Timeout: 10 * time.Second,
	}
	for {
		if err := h.serveLink(*primary, cfg); err != nil {
			slog.Warn("spike-host: link ended", "error", err)
		}
		time.Sleep(time.Second)
	}
}

// openJournal reads the journal back. A call with no result is one the last
// agent died in: it is answered as interrupted.
func (h *host) openJournal() error {
	path := filepath.Join(h.dir, "journal.jsonl")
	if f, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var l journalLine
			if json.Unmarshal(sc.Bytes(), &l) != nil {
				continue
			}
			op := h.ops[l.Call.OpID]
			if op == nil {
				op = &hostOp{done: make(chan struct{}), res: Result{OpID: l.Call.OpID, Status: StatusInterrupted, Err: "the host agent stopped during this call"}}
				close(op.done)
				h.ops[l.Call.OpID] = op
				h.note(l.Call)
			}
			if l.Result != nil {
				op.res = *l.Result
			}
		}
		_ = f.Close()
	}
	var err error
	h.journal, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	return err
}

func (h *host) note(c Call) {
	if !hostOps[c.Op] && c.VM != "" {
		h.vms[c.VM] = vmSeq{c.Gen, c.Seq}
	}
}

func (h *host) write(l journalLine) error {
	l.At = time.Now().UTC().Format(time.RFC3339Nano)
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if _, err = h.journal.Write(append(data, '\n')); err != nil {
		return err
	}
	return h.journal.Sync()
}

// run answers one call: a repeat from the journal (after waiting for a call
// that still runs), a call for an older generation or sequence number with
// a refusal, anything else after writing it down.
func (h *host) run(c Call) Result {
	h.mu.Lock()
	if op := h.ops[c.OpID]; op != nil {
		h.mu.Unlock()
		<-op.done
		res := op.res
		res.Repeat = true
		return res
	}
	if last := h.vms[c.VM]; !hostOps[c.Op] && (c.Gen < last.gen || c.Gen == last.gen && c.Seq <= last.seq) {
		h.mu.Unlock()
		return Result{OpID: c.OpID, Status: StatusRefused, Err: fmt.Sprintf("generation %d sequence %d is not after %d/%d", c.Gen, c.Seq, last.gen, last.seq)}
	}
	op := &hostOp{done: make(chan struct{})}
	if err := h.write(journalLine{Phase: "begin", Call: c}); err != nil {
		h.mu.Unlock()
		return Result{OpID: c.OpID, Status: StatusRefused, Err: "journal: " + err.Error()}
	}
	h.ops[c.OpID] = op
	h.note(c)
	h.mu.Unlock()

	if c.KillAfterMS > 0 {
		// The test's kill of the agent mid-call: SIGKILL, as kill -9 would.
		time.AfterFunc(time.Duration(c.KillAfterMS*float64(time.Millisecond)), func() {
			slog.Warn("spike-host: killing myself mid-call, as the test asked", "op", c.Op, "vm", c.VM)
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		})
	}
	var watch *recordWatch
	if c.Watch && c.VM != "" {
		watch = h.watchRecord(c.VM)
	}
	start := time.Now()
	res := h.do(c)
	res.OpID = c.OpID
	res.HostMS = ms(time.Since(start))
	if watch != nil {
		res.Watch = watch.stop()
	}
	if c.VM != "" && !hostOps[c.Op] || c.Op == "state" {
		if st, stErr := h.eng.State(context.Background(), c.VM); stErr == nil {
			st2 := st
			res.State = &st2
			res.Snapshot = h.eng.SnapshotPresent(c.VM)
		}
	}
	h.mu.Lock()
	op.res = res
	if err := h.write(journalLine{Phase: "end", Call: c, Result: &res}); err != nil {
		slog.Error("spike-host: journal", "error", err)
	}
	h.mu.Unlock()
	close(op.done)
	return res
}

func (h *host) do(c Call) Result {
	res := Result{Status: StatusDone}
	fail := func(err error) Result {
		if err != nil {
			res.Status, res.Err = StatusFailed, err.Error()
		}
		return res
	}
	switch c.Op {
	case "list":
		keys, err := h.eng.Keys()
		if err != nil {
			return fail(err)
		}
		h.mu.Lock()
		seqs := make(map[string]vmSeq, len(h.vms))
		for k, v := range h.vms {
			seqs[k] = v
		}
		h.mu.Unlock()
		for _, key := range keys {
			info := VMInfo{Key: key, Gen: seqs[key].gen, Seq: seqs[key].seq, Snapshot: h.eng.SnapshotPresent(key)}
			if st, err := h.eng.State(context.Background(), key); err == nil {
				info.State = &st
			}
			res.VMs = append(res.VMs, info)
		}
		frozen, _ := groupFrozen()
		res.GroupFrozen, res.Fenced = frozen, fenced()
		return res
	case "thaw-group":
		err := errors.Join(unfence(), thawGroup())
		(&eventLog{path: filepath.Join(h.dir, "freeze.jsonl")}).add(map[string]any{"event": "thawed", "by": "primary", "error": fmt.Sprint(err)})
		return fail(err)
	case "freeze-group":
		return fail(guardGroup(h.dir, "call", false, 0))
	case "need", "unneed":
		h.mu.Lock()
		h.needs[c.VM] = c.Op == "need"
		h.mu.Unlock()
		if c.Op == "need" {
			return fail(h.eng.Thaw(c.VM))
		}
		return res
	case "hold":
		// A hold is a per-VM freeze the brake never thaws: it thaws only
		// the VMs it froze itself.
		_, err := h.eng.Freeze(c.VM)
		return fail(err)
	case "release":
		return fail(h.eng.Thaw(c.VM))
	case "state":
		return res
	case "create-git":
		spec, base, err := h.gitSpec(c)
		if err != nil {
			return fail(err)
		}
		res.Note = base
		c.Op, c.Spec = "create", spec
	}
	steps, err := engineOp(h.eng, h.capture, c)
	res.Steps = steps
	if err == nil && c.Op == "create" && c.RemoteHome {
		if err = h.eng.SetRemoteHome(c.VM); err == nil {
			err = h.listenHome(c.VM)
		}
	}
	if err == nil && c.Op == "destroy" {
		h.closeHome(c.VM)
		_ = h.git.RemoveRunCheckout(context.Background(), domain.RunID(c.VM))
		_ = h.git.RemoveRunHistory(context.Background(), domain.RunID(c.VM))
	}
	return fail(err)
}

type recordWatch struct {
	stopped chan struct{}
	done    chan []string
}

// watchRecord samples key's record every 2 ms and keeps each change, to
// see whether it ever reads exited partway through an operation.
func (h *host) watchRecord(key string) *recordWatch {
	w := &recordWatch{stopped: make(chan struct{}), done: make(chan []string, 1)}
	go func() {
		start := time.Now()
		var seen []string
		last := ""
		for stopping := false; ; {
			select {
			case <-w.stopped:
				stopping = true
			default:
			}
			booted, exited, saved, resumed, err := h.eng.Record(key)
			now := fmt.Sprintf("booted=%t exited=%t saved=%t resumed=%t", booted, exited, saved, resumed)
			if err != nil {
				now = "error: " + err.Error()
			}
			if now != last {
				seen = append(seen, fmt.Sprintf("%.1fms %s", ms(time.Since(start)), now))
				last = now
			}
			if stopping {
				w.done <- seen
				return
			}
			select {
			case <-w.stopped:
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	return w
}

func (w *recordWatch) stop() []string {
	close(w.stopped)
	return <-w.done
}

func (h *host) serveLink(addr string, cfg *ssh.ClientConfig) error {
	tcp, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return err
	}
	conn, chans, reqs, err := ssh.NewClientConn(tcp, addr, cfg)
	if err != nil {
		_ = tcp.Close()
		return err
	}
	defer func() { _ = conn.Close() }()
	h.mu.Lock()
	h.conn = conn
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.conn == conn {
			h.conn = nil
		}
		h.mu.Unlock()
	}()
	slog.Info("spike-host: link up", "primary", addr)
	go func() {
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(req.Type == reqPing, nil)
			}
		}
	}()
	go h.beat(conn)
	for nc := range chans {
		switch nc.ChannelType() {
		case chanCall:
			go h.serveCall(nc)
		case chanStream:
			go h.serveStream(nc)
		default:
			_ = nc.Reject(ssh.UnknownChannelType, "unknown channel")
		}
	}
	return conn.Wait()
}

func (h *host) serveCall(nc ssh.NewChannel) {
	var c Call
	if err := json.Unmarshal(nc.ExtraData(), &c); err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	res := h.run(c)
	_ = json.NewEncoder(ch).Encode(res)
	_ = ch.CloseWrite()
	_ = ch.Close()
}

// serveStream joins the channel to the VM's vsock device. The primary's
// guest client writes the CONNECT line itself, so the bytes are untouched.
func (h *host) serveStream(nc ssh.NewChannel) {
	var r streamRequest
	if err := json.Unmarshal(nc.ExtraData(), &r); err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	conn, err := net.Dial("unix", h.eng.VsockPath(r.VM))
	if err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		_ = conn.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	pipe(ch, conn)
}

// listenHome takes the guest's connections to its home (vsock port 1023,
// which the engine links here) and opens a channel to the primary for
// each. With no link it waits up to a minute for one: a home stalls while
// the link is down.
func (h *host) listenHome(key string) error {
	path := h.eng.Path(key, vm.SpikeHomeSocket)
	_ = os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	h.mu.Lock()
	if old := h.homes[key]; old != nil {
		_ = old.Close()
	}
	h.homes[key] = l
	h.mu.Unlock()
	payload, _ := json.Marshal(streamRequest{VM: key})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				var conn ssh.Conn
				for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
					h.mu.Lock()
					conn = h.conn
					h.mu.Unlock()
					if conn != nil {
						break
					}
				}
				if conn == nil {
					_ = c.Close()
					return
				}
				ch, reqs, err := conn.OpenChannel(chanHome, payload)
				if err != nil {
					_ = c.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				pipe(ch, c)
			}()
		}
	}()
	return nil
}

func (h *host) closeHome(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if l := h.homes[key]; l != nil {
		_ = l.Close()
		delete(h.homes, key)
	}
}

// beat sends a heartbeat every two seconds and times each answer on this
// machine's clock. It writes one line per answer to heartbeat.jsonl and the
// answer's time to last-answer, pushes the freeze timer back, and after the
// grace period with no answer freezes the group and closes the link.
func (h *host) beat(conn ssh.Conn) {
	log, err := os.OpenFile(filepath.Join(h.dir, "heartbeat.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		slog.Error("spike-host: heartbeat log", "error", err)
		return
	}
	defer func() { _ = log.Close() }()
	var mu sync.Mutex
	last := time.Now()
	start := time.Now()
	tick := time.NewTicker(beatEvery)
	defer tick.Stop()
	closed := make(chan struct{})
	go func() { _ = conn.Wait(); close(closed) }()
	pushes := make(chan struct{}, 1)
	go func() {
		for {
			select {
			case <-closed:
				return
			case <-pushes:
				if err := pushTimer(); err != nil {
					slog.Warn("spike-host: freeze timer", "error", err)
				}
			}
		}
	}()
	for seq := 1; ; seq++ {
		select {
		case <-closed:
			return
		case <-tick.C:
		}
		mu.Lock()
		silent := time.Since(last)
		mu.Unlock()
		if silent > grace {
			slog.Warn("spike-host: no heartbeat answer for the grace period; freezing the group and closing the link", "silent", silent)
			if err := guardGroup(h.dir, "agent", false, 0); err != nil {
				slog.Error("spike-host: group freeze", "error", err)
			}
			_ = conn.Close()
			return
		}
		due := start.Add(time.Duration(seq) * beatEvery)
		go func() {
			sent := time.Now()
			if _, _, err := conn.SendRequest(reqBeat, true, nil); err != nil {
				return
			}
			now := time.Now()
			mu.Lock()
			last = now
			line := fmt.Sprintf("{\"at\":%q,\"seq\":%d,\"rtt_ms\":%.3f,\"late_ms\":%.3f}\n", now.UTC().Format(time.RFC3339Nano), seq,
				float64(now.Sub(sent).Microseconds())/1000, float64(now.Sub(due).Microseconds())/1000)
			_, _ = log.WriteString(line)
			_ = os.WriteFile(filepath.Join(h.dir, "last-answer.tmp"), []byte(now.UTC().Format(time.RFC3339Nano)), 0o644)
			_ = os.Rename(filepath.Join(h.dir, "last-answer.tmp"), filepath.Join(h.dir, "last-answer"))
			mu.Unlock()
			select {
			case pushes <- struct{}{}:
			default:
			}
		}()
	}
}
