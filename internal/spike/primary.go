package spike

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// primaryLine is one line of the primary's journal: placement, generation
// and operation before the call, and what came back.
type primaryLine struct {
	At     string  `json:"at"`
	Phase  string  `json:"phase"` // sent, result, unknown
	Host   string  `json:"host"`
	Call   Call    `json:"call"`
	Result *Result `json:"result,omitempty"`
	Err    string  `json:"err,omitempty"`
}

type primary struct {
	dir string

	mu      sync.Mutex
	conn    *ssh.ServerConn
	up      chan struct{} // closed while a link is up
	journal *os.File
	seq     map[string]int64
	gen     map[string]int64
	ended   map[string]bool
	tunnels map[string]net.Listener
	// onUp runs in its own goroutine each time a link comes up.
	onUp func()
}

func newPrimary(dir, listen string) (*primary, error) {
	if err := os.MkdirAll(filepath.Join(dir, "tunnel"), 0o700); err != nil {
		return nil, err
	}
	signer, err := loadOrMakeKey(filepath.Join(dir, "primary_key"))
	if err != nil {
		return nil, err
	}
	p := &primary{dir: dir, up: make(chan struct{}), seq: map[string]int64{}, gen: map[string]int64{}, ended: map[string]bool{}, tunnels: map[string]net.Listener{}}
	p.readJournal()
	if p.journal, err = os.OpenFile(filepath.Join(dir, "journal.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
		return nil, err
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		// Read at each sign-in, so a host key can be added while this runs.
		host, err := readPublicKey(filepath.Join(dir, "host_key.pub"))
		if err != nil {
			return nil, err
		}
		if meta.User() != linkUser || !bytes.Equal(key.Marshal(), host.Marshal()) {
			return nil, errors.New("not the joined host")
		}
		return &ssh.Permissions{}, nil
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			tcp, err := l.Accept()
			if err != nil {
				return
			}
			go p.accept(tcp, cfg)
		}
	}()
	return p, nil
}

// accept serves one link. The newest link replaces the one before it; the
// plan's rule (a second connection with a connected key is not served) is
// not built.
func (p *primary) accept(tcp net.Conn, cfg *ssh.ServerConfig) {
	conn, chans, reqs, err := ssh.NewServerConn(tcp, cfg)
	if err != nil {
		slog.Warn("spike-primary: link refused", "error", err)
		_ = tcp.Close()
		return
	}
	go func() {
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(req.Type == reqBeat, nil)
			}
		}
	}()
	go func() {
		for nc := range chans {
			if nc.ChannelType() != chanHome {
				_ = nc.Reject(ssh.Prohibited, "the host opens only home channels")
				continue
			}
			go p.serveHome(nc)
		}
	}()
	p.mu.Lock()
	if p.conn != nil {
		_ = p.conn.Close()
	} else {
		close(p.up)
	}
	p.conn = conn
	onUp := p.onUp
	p.mu.Unlock()
	slog.Info("spike-primary: link up")
	if onUp != nil {
		go onUp()
	}
	_ = conn.Wait()
	p.mu.Lock()
	if p.conn == conn {
		p.conn, p.up = nil, make(chan struct{})
	}
	p.mu.Unlock()
	slog.Info("spike-primary: link down")
}

// link waits for a link.
func (p *primary) link(ctx context.Context) (*ssh.ServerConn, error) {
	for {
		p.mu.Lock()
		conn, up := p.conn, p.up
		p.mu.Unlock()
		if conn != nil {
			return conn, nil
		}
		select {
		case <-up:
		case <-ctx.Done():
			return nil, fmt.Errorf("no link to the host: %w", ctx.Err())
		}
	}
}

func (p *primary) write(l primaryLine) error {
	l.At, l.Host = time.Now().UTC().Format(time.RFC3339Nano), "host"
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err = p.journal.Write(append(data, '\n')); err != nil {
		return err
	}
	return p.journal.Sync()
}

// Call writes the next operation of vm's generation down, then sends it.
// An error means the outcome is unknown: Send the same Call again after the
// link is back.
func (p *primary) Call(ctx context.Context, vm string, gen int64, op string, spec *runtime.Spec) (Call, Result, error) {
	p.mu.Lock()
	p.seq[vm]++
	c := Call{OpID: newID(), VM: vm, Gen: gen, Seq: p.seq[vm], Op: op, Spec: spec}
	p.mu.Unlock()
	if err := p.write(primaryLine{Phase: "sent", Call: c}); err != nil {
		return c, Result{}, err
	}
	res, err := p.Send(ctx, c)
	return c, res, err
}

// Send sends c, which the journal already holds, and records what came back.
func (p *primary) Send(ctx context.Context, c Call) (Result, error) {
	res, err := p.send(ctx, c)
	if err != nil {
		_ = p.write(primaryLine{Phase: "unknown", Call: Call{OpID: c.OpID, VM: c.VM, Gen: c.Gen, Seq: c.Seq, Op: c.Op}, Err: err.Error()})
		return res, err
	}
	return res, p.write(primaryLine{Phase: "result", Call: Call{OpID: c.OpID, VM: c.VM, Gen: c.Gen, Seq: c.Seq, Op: c.Op}, Result: &res})
}

func (p *primary) send(ctx context.Context, c Call) (Result, error) {
	conn, err := p.link(ctx)
	if err != nil {
		return Result{}, err
	}
	payload, err := json.Marshal(c)
	if err != nil {
		return Result{}, err
	}
	ch, reqs, err := conn.OpenChannel(chanCall, payload)
	if err != nil {
		return Result{}, fmt.Errorf("call %s %s: %w", c.Op, c.VM, err)
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = ch.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = ch.Close() })
	defer stop()
	var res Result
	if err = json.NewDecoder(ch).Decode(&res); err != nil {
		return Result{}, fmt.Errorf("call %s %s: no answer: %w", c.Op, c.VM, err)
	}
	return res, nil
}

// Tunnel returns a Unix socket that stands for vm's vsock device on the
// host: each connection to it becomes one channel on the link, so
// guest.Dial and guest.DialGit take it as they take a local VM's socket.
func (p *primary) Tunnel(vm string) (string, error) {
	path := filepath.Join(p.dir, "tunnel", vm+".sock")
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tunnels[vm] != nil {
		return path, nil
	}
	_ = os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return "", err
	}
	p.tunnels[vm] = l
	payload, _ := json.Marshal(streamRequest{VM: vm})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				p.mu.Lock()
				conn := p.conn
				p.mu.Unlock()
				if conn == nil {
					_ = c.Close()
					return
				}
				ch, reqs, err := conn.OpenChannel(chanStream, payload)
				if err != nil {
					_ = c.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				pipe(ch, c)
			}()
		}
	}()
	return path, nil
}

func (p *primary) closeTunnel(vm string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if l := p.tunnels[vm]; l != nil {
		_ = l.Close()
		delete(p.tunnels, vm)
	}
}

// Ping times one round trip on the link, on the primary's clock.
func (p *primary) Ping(ctx context.Context) (time.Duration, error) {
	conn, err := p.link(ctx)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	if _, _, err = conn.SendRequest(reqPing, true, nil); err != nil {
		return 0, err
	}
	return time.Since(start), nil
}

// PrimaryMain is cmd/spike-primary.
func PrimaryMain(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: spike-primary proxy|proxyctl|key|bench-local|bench-remote [flags]")
	}
	switch args[0] {
	case "proxy":
		return ProxyMain(args[1:])
	case "proxyctl":
		fs := flag.NewFlagSet("proxyctl", flag.ExitOnError)
		ctl := fs.String("ctl", "127.0.0.1:7424", "the proxy's control port")
		_ = fs.Parse(args[1:])
		out, err := ProxyCtl(*ctl, strings.Join(fs.Args(), " "))
		fmt.Println(out)
		return err
	case "key":
		fs := flag.NewFlagSet("key", flag.ExitOnError)
		dir := fs.String("dir", "/var/lib/aether/spike-primary", "data directory")
		_ = fs.Parse(args[1:])
		if err := os.MkdirAll(*dir, 0o700); err != nil {
			return err
		}
		signer, err := loadOrMakeKey(filepath.Join(*dir, "primary_key"))
		if err != nil {
			return err
		}
		fmt.Printf("%s", ssh.MarshalAuthorizedKey(signer.PublicKey()))
		return nil
	case "serve":
		return serveMain(args[1:])
	case "ctl":
		return ctlMain(args[1:])
	case "homeserve":
		return homeServeMain(args[1:])
	case "bench-local":
		return benchLocalMain(args[1:])
	case "refresh-local":
		return refreshLocalMain(args[1:])
	case "bench-remote":
		return benchRemoteMain(args[1:])
	}
	return fmt.Errorf("unknown command %q", args[0])
}
