package spike

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// readJournal restores each VM's generation and last sequence number, and
// the generations the primary ended, so a restarted primary numbers on.
func (p *primary) readJournal() {
	f, err := os.Open(filepath.Join(p.dir, "journal.jsonl"))
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var l primaryLine
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.Call.VM == "" {
			continue
		}
		switch l.Phase {
		case "sent":
			if !hostOps[l.Call.Op] {
				p.seq[l.Call.VM] = max(p.seq[l.Call.VM], l.Call.Seq)
			}
			p.gen[l.Call.VM] = max(p.gen[l.Call.VM], l.Call.Gen)
		case "ended":
			p.ended[l.Call.VM] = true
		}
	}
}

// genOf is the VM's current generation, 1 for one never seen.
func (p *primary) genOf(vm string) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gen[vm] == 0 {
		p.gen[vm] = 1
	}
	return p.gen[vm]
}

// End marks vm's generation ended, as a fork does: the journal holds it
// before anything else happens.
func (p *primary) End(vm string) error {
	if err := p.write(primaryLine{Phase: "ended", Call: Call{VM: vm, Gen: p.genOf(vm)}}); err != nil {
		return err
	}
	p.mu.Lock()
	p.ended[vm] = true
	p.mu.Unlock()
	return nil
}

func (p *primary) isEnded(vm string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended[vm]
}

// knows says whether the primary ever placed vm on the host.
func (p *primary) knows(vm string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gen[vm] > 0
}

// callOpts are the test hooks and extras of one call.
type callOpts struct {
	spec       *runtime.Spec
	remoteHome bool
	killAfter  float64
	watch      bool
	// cutAfter > 0 cuts the link (the proxy) that long after the call is
	// sent, and heals it cutFor later.
	cutAfter, cutFor time.Duration
	ctl              string
	noRetry          bool
}

// Attempt is one send of a call and what came of it.
type Attempt struct {
	At     string  `json:"at"`
	Result *Result `json:"result,omitempty"`
	Err    string  `json:"unknown,omitempty"`
}

// Do writes the call down and sends it; an answer that does not come makes
// it unknown, and it is sent again, the same call, once a link is back,
// until an answer comes or ctx ends. It never goes to another machine.
func (p *primary) Do(ctx context.Context, vm, op string, o callOpts) (Call, Result, []Attempt, error) {
	gen := int64(0)
	if vm != "" {
		gen = p.genOf(vm)
	}
	p.mu.Lock()
	seq := int64(0)
	if !hostOps[op] && vm != "" {
		p.seq[vm]++
		seq = p.seq[vm]
	}
	c := Call{OpID: newID(), VM: vm, Gen: gen, Seq: seq, Op: op, Spec: o.spec, RemoteHome: o.remoteHome, KillAfterMS: o.killAfter, Watch: o.watch}
	p.mu.Unlock()
	if err := p.write(primaryLine{Phase: "sent", Call: c}); err != nil {
		return c, Result{}, nil, err
	}
	if o.cutAfter > 0 {
		time.AfterFunc(o.cutAfter, func() {
			if out, err := ProxyCtl(o.ctl, "cut"); err != nil {
				slog.Error("spike-primary: cut", "out", out, "error", err)
			}
			time.AfterFunc(o.cutFor, func() {
				if out, err := ProxyCtl(o.ctl, "heal"); err != nil {
					slog.Error("spike-primary: heal", "out", out, "error", err)
				}
			})
		})
	}
	var attempts []Attempt
	for {
		at := time.Now().UTC().Format(time.RFC3339Nano)
		res, err := p.Send(ctx, c)
		if err == nil {
			r := res
			attempts = append(attempts, Attempt{At: at, Result: &r})
			return c, res, attempts, nil
		}
		attempts = append(attempts, Attempt{At: at, Err: err.Error()})
		if o.noRetry || ctx.Err() != nil {
			return c, res, attempts, err
		}
		// Not before the link that failed is seen gone.
		select {
		case <-ctx.Done():
			return c, res, attempts, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// serveHome joins a home channel the host opened to the file service
// process of its VM, which listens on tunnel/<vm>.home.sock.
func (p *primary) serveHome(nc ssh.NewChannel) {
	var r streamRequest
	if err := json.Unmarshal(nc.ExtraData(), &r); err != nil || r.VM == "" || filepath.Base(r.VM) != r.VM {
		_ = nc.Reject(ssh.ConnectionFailed, fmt.Sprintf("bad home request: %v", err))
		return
	}
	conn, err := net.Dial("unix", filepath.Join(p.dir, "tunnel", r.VM+".home.sock"))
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
