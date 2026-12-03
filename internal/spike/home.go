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
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
)

// mutating are the home service's calls whose replay can change files.
var mutating = map[string]bool{"Setattr": true, "Mknod": true, "Symlink": true, "Link": true, "Remove": true,
	"Rename": true, "Open": true, "Write": true, "Release": true, "Fsync": true}

const keptFor = 3 * time.Minute

type keptResult struct {
	done chan struct{}
	resp any
	err  error
	at   time.Time
}

// trackingListener remembers its connections so the test can drop them all
// between an operation and its answer.
type trackingListener struct {
	net.Listener
	mu    sync.Mutex
	conns map[net.Conn]bool
}

func (l *trackingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.mu.Lock()
		l.conns[c] = true
		l.mu.Unlock()
	}
	return c, err
}

func (l *trackingListener) dropAll() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for c := range l.conns {
		_ = c.Close()
		delete(l.conns, c)
	}
}

// homeServeMain is `spike-primary homeserve`: one VM's file service on the
// primary, a process (and unit) of its own, as the plan says. With -kept it
// keeps the result of each mutating call by the request id the guest sends
// and answers a repeat from it; a repeat (attempt > 1) whose result it does
// not hold fails instead of running. A file <sock>.drop holding a method
// name drops every connection after the next such call ran and before its
// answer is written; "lose" after the name also forgets the kept results.
func homeServeMain(args []string) error {
	fs := flag.NewFlagSet("homeserve", flag.ExitOnError)
	sock := fs.String("sock", "", "socket the primary joins the VM's home channels to")
	root := fs.String("root", "", "the home directory")
	kept := fs.Bool("kept", false, "keep results by request id")
	_ = fs.Parse(args)
	_ = os.Remove(*sock)
	l, err := net.Listen("unix", *sock)
	if err != nil {
		return err
	}
	tl := &trackingListener{Listener: l, conns: map[net.Conn]bool{}}
	log := &eventLog{path: *sock + ".log"}
	var mu sync.Mutex
	results := map[string]*keptResult{}
	intercept := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		method := path.Base(info.FullMethod)
		md, _ := metadata.FromIncomingContext(ctx)
		id, attempt := first(md.Get(home.RequestIDKey)), first(md.Get(home.AttemptKey))
		dropFile := *sock + ".drop"
		drop := false
		lose := false
		if data, err := os.ReadFile(dropFile); err == nil {
			f := strings.Fields(string(data))
			if len(f) > 0 && f[0] == method {
				drop = os.Remove(dropFile) == nil
				lose = len(f) > 1 && f[1] == "lose"
			}
		}
		var resp any
		var err error
		outcome := "ran"
		if *kept && id != "" && mutating[method] {
			mu.Lock()
			for k, r := range results {
				if time.Since(r.at) > keptFor {
					delete(results, k)
				}
			}
			r := results[id]
			switch {
			case r != nil:
				mu.Unlock()
				<-r.done
				resp, err, outcome = r.resp, r.err, "repeat answered from the kept result"
			case attempt != "1":
				mu.Unlock()
				resp, err, outcome = nil, status.Errorf(codes.Aborted, "spike: %s attempt %s of request %s: its result is lost, so it is not run again", method, attempt, id), "refused: result lost"
			default:
				r = &keptResult{done: make(chan struct{}), at: time.Now()}
				results[id] = r
				mu.Unlock()
				resp, err = handler(ctx, req)
				r.resp, r.err = resp, err
				close(r.done)
			}
		} else {
			resp, err = handler(ctx, req)
		}
		ev := map[string]any{"method": method, "id": id, "attempt": attempt, "outcome": outcome, "errno": errnoOf(resp), "error": errString(err)}
		if drop {
			if lose {
				mu.Lock()
				results = map[string]*keptResult{}
				mu.Unlock()
			}
			tl.dropAll()
			ev["dropped_answer"], ev["lost_kept_results"] = true, lose
			log.add(ev)
			return nil, status.Error(codes.Unavailable, "spike: the link dropped before the answer")
		}
		if mutating[method] || outcome != "ran" {
			log.add(ev)
		}
		return resp, err
	}
	cfg := home.Config{Shares: []home.Share{{Source: *root}}}
	return home.ServeWith(tl, cfg, home.Reserve{Dir: *root, MinFree: -1}, grpc.UnaryInterceptor(intercept))
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func errnoOf(resp any) int32 {
	if r, ok := resp.(interface{ GetErrno() int32 }); ok {
		return r.GetErrno()
	}
	return 0
}

func homeUnit(vm string) string { return "spike-home-" + vm }

func (d *daemon) homeRoot(vm string) string { return filepath.Join(d.p.dir, "homes", vm) }

// homeCommand: home-start <vm> [-kept] [-shared <name>], home-stop <vm>, home-drop <vm>
// <Method> [lose], b6-bench <vm>, b6-turn <vm> [n].
func (d *daemon) homeCommand(ctx context.Context, w io.Writer, name string, rest []string) error {
	if len(rest) == 0 {
		return fmt.Errorf("%s <vm> ...", name)
	}
	vm := rest[0]
	if filepath.Base(vm) != vm {
		return errors.New("bad VM name")
	}
	sock := filepath.Join(d.p.dir, "tunnel", vm+".home.sock")
	switch name {
	case "home-start":
		root := d.homeRoot(vm)
		kept := false
		for i := 1; i < len(rest); i++ {
			switch {
			case rest[i] == "-kept":
				kept = true
			case rest[i] == "-shared" && i+1 < len(rest) && filepath.Base(rest[i+1]) == rest[i+1]:
				root = filepath.Join(d.p.dir, "homes", "shared-"+rest[i+1])
				i++
			}
		}
		if err := os.MkdirAll(filepath.Join(root, ".local", "bin"), 0o755); err != nil {
			return err
		}
		for _, f := range [][2]string{{"spike-fsbench", "spike-fsbench"}, {"spike-writer", "spike-writer"}, {"acp-mock", ".local/bin/acp-mock"}} {
			if out, err := exec.Command("cp", "/var/lib/aether/spike-bin/"+f[0], filepath.Join(root, f[1])).CombinedOutput(); err != nil {
				return fmt.Errorf("cp %s: %w: %s", f[0], err, out)
			}
		}
		self, _ := os.Executable()
		argv := []string{"systemd-run", "--quiet", "--collect", "--unit=" + homeUnit(vm), self, "homeserve", "--sock", sock, "--root", root}
		if kept {
			argv = append(argv, "--kept")
		}
		_ = exec.Command("systemctl", "stop", homeUnit(vm)).Run()
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		fmt.Fprintf(w, "%s %s\n", strings.Join(argv, " "), out)
		return err
	case "home-stop":
		out, err := exec.Command("systemctl", "stop", homeUnit(vm)).CombinedOutput()
		fmt.Fprintf(w, "%s", out)
		return err
	case "home-drop":
		if len(rest) < 2 {
			return errors.New("home-drop <vm> <Method> [lose]")
		}
		return os.WriteFile(sock+".drop", []byte(strings.Join(rest[1:], " ")), 0o600)
	case "b6-bench":
		out, code, err := d.exec(ctx, vm, "/root/spike-fsbench")
		_, _ = w.Write(out)
		if err != nil || code != 0 {
			return fmt.Errorf("fsbench exit %d: %v", code, err)
		}
		return nil
	case "b6-turn":
		n := 5
		if len(rest) > 1 {
			n, _ = strconv.Atoi(rest[1])
		}
		var starts, turns, totals []float64
		for range n {
			s, t, err := d.agentTurn(ctx, vm)
			if err != nil {
				return err
			}
			starts, turns, totals = append(starts, s), append(turns, t), append(totals, s+t)
		}
		printJSON(w, map[string]any{"vm": vm, "turns": n, "start": dist(starts), "turn": dist(turns), "total": dist(totals)})
		return nil
	}
	return d.b5Command(ctx, w, name, rest)
}

// turnPrompt stands in for what an agent does to its home in a turn: read
// its settings, append to its transcript, list a directory.
const turnPrompt = "run mkdir -p /root/.spike-agent && touch /root/.spike-agent/settings.json && cat /root/.spike-agent/settings.json && for i in 1 2 3 4 5 6 7 8 9 10; do echo '{\"line\":'$i'}' >> /root/.spike-agent/transcript.jsonl; done && ls /root/.spike-agent && echo done"

// agentTurn starts the ACP mock from the home (/root/.local/bin/acp-mock),
// speaks ACP to it across the link as the bridge does, and runs one turn.
// It returns the time to the agent's answer to initialize and the time of
// the turn, ms.
func (d *daemon) agentTurn(ctx context.Context, vm string) (float64, float64, error) {
	c, err := d.client(vm)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	start := time.Now()
	p, err := c.Spawn(ctx, guest.ProcessSpec{ID: "agent-" + newID(), Argv: []string{"/root/.local/bin/acp-mock"}, Env: benchEnv, Dir: "/root", Lossless: true})
	if err != nil {
		return 0, 0, err
	}
	att := p.Attach(true)
	defer func() { _ = att.Close() }()
	go func() { _, _ = io.Copy(io.Discard, att.Stderr()) }()
	r := bufio.NewReader(att.Stdout())
	send := func(id int, method string, params any) error {
		data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		_, err := att.Stdin().Write(append(data, '\n'))
		return err
	}
	await := func(id int) (json.RawMessage, error) {
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return nil, err
			}
			var m struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if json.Unmarshal(line, &m) != nil || m.ID == nil || m.Method != "" {
				continue
			}
			if *m.ID == id {
				if len(m.Error) > 0 {
					return nil, fmt.Errorf("acp error: %s", m.Error)
				}
				return m.Result, nil
			}
		}
	}
	if err = send(1, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}); err != nil {
		return 0, 0, err
	}
	if _, err = await(1); err != nil {
		return 0, 0, fmt.Errorf("initialize: %w", err)
	}
	started := ms(time.Since(start))
	turn := time.Now()
	if err = send(2, "session/new", map[string]any{"cwd": "/root", "mcpServers": []any{}}); err != nil {
		return 0, 0, err
	}
	res, err := await(2)
	if err != nil {
		return 0, 0, fmt.Errorf("session/new: %w", err)
	}
	var sess struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(res, &sess)
	if err = send(3, "session/prompt", map[string]any{"sessionId": sess.SessionID, "prompt": []any{map[string]any{"type": "text", "text": turnPrompt}}}); err != nil {
		return 0, 0, err
	}
	if res, err = await(3); err != nil {
		return 0, 0, fmt.Errorf("prompt: %w", err)
	}
	took := ms(time.Since(turn))
	if !strings.Contains(string(res), "end_turn") {
		return 0, 0, fmt.Errorf("turn ended %s", res)
	}
	_ = att.Stdin().Close()
	_ = p.CloseStdin(ctx)
	if _, err := p.Wait(ctx); err != nil {
		slog.Warn("spike: agent exit", "error", err)
	}
	return started, took, nil
}
