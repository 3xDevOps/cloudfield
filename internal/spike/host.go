package spike

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

const (
	beatEvery = 2 * time.Second
	grace     = 30 * time.Second
)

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
	capture *stepCapture
	dir     string

	mu      sync.Mutex
	journal *os.File
	ops     map[string]*hostOp
	vms     map[string]vmSeq
}

// HostMain is cmd/spike-host.
func HostMain(args []string) error {
	fs := flag.NewFlagSet("spike-host", flag.ExitOnError)
	dir := fs.String("dir", "/var/lib/aether/spike-host", "data directory; VMs go under <dir>/vm")
	kernel := fs.String("kernel", "", "guest kernel")
	server := fs.String("server", "", "aether-server built from this tree (monitor and helper)")
	primary := fs.String("primary", "", "address of the primary's link port (the fault proxy)")
	keyPath := fs.String("key", "", "this host's key; made when missing (default <dir>/host_key)")
	primaryKey := fs.String("primary-key", "", "the primary's public host key, pinned (default <dir>/primary_key.pub)")
	_ = fs.Parse(args)
	if err := os.MkdirAll(*dir, 0o700); err != nil {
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
	eng, err := vm.NewSpike(*dir, *kernel, *server)
	if err != nil {
		return err
	}
	h := &host{eng: eng, capture: capture, dir: *dir, ops: map[string]*hostOp{}, vms: map[string]vmSeq{}}
	if err = h.openJournal(); err != nil {
		return err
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
				op = &hostOp{done: make(chan struct{}), res: Result{OpID: l.Call.OpID, Status: StatusInterrupted}}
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
	if c.Op != "state" {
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
	if last := h.vms[c.VM]; c.Op != "state" && (c.Gen < last.gen || c.Gen == last.gen && c.Seq <= last.seq) {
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

	start := time.Now()
	steps, err := engineOp(h.eng, h.capture, c)
	res := Result{OpID: c.OpID, Status: StatusDone, Steps: steps, HostMS: float64(time.Since(start).Microseconds()) / 1000}
	if err != nil {
		res.Status, res.Err = StatusFailed, err.Error()
	}
	if st, stErr := h.eng.State(context.Background(), c.VM); stErr == nil {
		res.State = &st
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

// beat sends a heartbeat every two seconds and times each answer on this
// machine's clock. It writes one line per answer to heartbeat.jsonl and
// closes the link when no answer came for the grace period. Freezing the
// VMs' group at that point is not built yet.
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
			slog.Warn("spike-host: no heartbeat answer for the grace period; closing the link", "silent", silent)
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
			mu.Unlock()
		}()
	}
}
