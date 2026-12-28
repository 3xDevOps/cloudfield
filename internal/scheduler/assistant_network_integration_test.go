//go:build integration

package scheduler

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// recordingEgress stands in for the egress proxy behind egress.sock: it
// records each CONNECT and refuses it, so no request leaves the test.
type recordingEgress struct {
	mu       sync.Mutex
	connects []string
}

func (r *recordingEgress) ServeAssistant(dir string, _ domain.MemberID, _ string) (io.Closer, error) {
	path := filepath.Join(dir, egress.AssistantSocket)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0o666); err != nil {
		_ = ln.Close()
		return nil, err
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.connects = append(r.connects, req.Method+" "+req.Host)
		r.mu.Unlock()
		http.Error(w, "recorded", http.StatusForbidden)
	}), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return srv, nil
}

func (r *recordingEgress) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.connects)
}

// TestIntegrationAssistantNetworkRule runs each pinned adapter and CLI in
// the real Assistant container with the sandbox on and a made-up sign-in:
// its first call out arrives as a CONNECT to its agent's host on
// egress.sock, it names no host off the list, a direct connection fails and
// lo is its only interface.
func TestIntegrationAssistantNetworkRule(t *testing.T) {
	image := os.Getenv("CLOUDFIELD_ACP_IMAGE")
	if image == "" {
		t.Skip("set CLOUDFIELD_ACP_IMAGE to the standard image; the adapters install from the npm registry")
	}
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			docker, err := runtime.NewDocker(runtime.WithLabels(map[string]string{"cloudfield.test": t.Name()}), runtime.WithNetworkMode("bridge"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = docker.Close() })
			proxy := &recordingEgress{}
			// The socket path must fit in a sockaddr_un.
			assistantDir, err := os.MkdirTemp("", "asn-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(assistantDir) })
			e := newTestEnv(t, func(c *Config) {
				c.AssistantDir = assistantDir
				c.Runtime = docker
				c.AssistantSandbox = true
				c.AssistantEgress = proxy
				_, c.AssistantIssuer = newFakeIssuer(t)
			})
			e.sched.cfg.StandardImage = image
			e.sched.cfg.ServerBinary = buildStatic(t, "./cmd/cloudfield-server", "cloudfield-server")
			withCoordination(t, e)
			ctx := t.Context()
			member := e.member.ID
			t.Cleanup(func() {
				cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_ = e.sched.RemoveAssistant(cctx, member)
			})
			signIn := map[string]map[string]string{
				"claude": {".claude/.credentials.json": `{"claudeAiOauth":{"accessToken":"made-up","refreshToken":"ada~0","expiresAt":4102444800000,"scopes":["user:inference"]}}`},
				"codex":  {".codex/auth.json": `{"auth_mode":"chatgpt","tokens":{"access_token":"` + codexToken("acct-ada") + `","refresh_token":"acct-ada~0"}}`},
			}[agent]
			seedHome(t, AssistantHomeDir(assistantDir, member), signIn)
			if err = e.sched.markAssistantSignIn(member, agent); err != nil {
				t.Fatal(err)
			}
			model := ""
			if agent == "codex" {
				model = "gpt-5.5"
			}
			launch, err := e.sched.AssistantAdapter(agent)
			if err != nil {
				t.Fatal(err)
			}
			exec, err := e.sched.StartAssistantExec(ctx, member, agent, model, runtime.ExecSpec{Argv: launch.Argv, CreationKey: "assistant-network", Env: launch.Env}, func() {})
			if err != nil {
				t.Fatalf("StartAssistantExec: %v", err)
			}
			defer func() {
				stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_, _ = exec.Stop(stopCtx, time.Second)
				_ = exec.Detach()
			}()
			in, out := exec.Attachment().Stdin(), bufio.NewReader(exec.Attachment().Stdout())
			go func() { _, _ = io.Copy(io.Discard, exec.Attachment().Stderr()) }()
			send := func(line string) {
				if _, err := io.WriteString(in, line+"\n"); err != nil {
					t.Fatal(err)
				}
			}
			go func() {
				for {
					if _, err := out.ReadString('\n'); err != nil {
						return
					}
				}
			}()
			send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}`)
			send(`{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/assistant","mcpServers":[]}}`)

			hosts := egress.AssistantHosts[agent]
			deadline := time.Now().Add(2 * time.Minute)
			for len(proxy.seen()) == 0 && time.Now().Before(deadline) {
				time.Sleep(200 * time.Millisecond)
			}
			seen := proxy.seen()
			if len(seen) == 0 {
				t.Fatalf("%s made no call through egress.sock", agent)
			}
			for _, c := range seen {
				method, target, _ := strings.Cut(c, " ")
				host, port, splitErr := net.SplitHostPort(target)
				if method != http.MethodConnect || splitErr != nil || port != "443" || !slices.Contains(hosts, host) {
					t.Errorf("%s sent %q through egress.sock; want only CONNECT to %v on 443", agent, c, hosts)
				}
			}

			cid := exec.Identity().ContainerID
			for name, script := range map[string]string{
				"interfaces":       "ls /sys/class/net",
				"direct to an IP":  "timeout 5 bash -c 'exec 3<>/dev/tcp/1.1.1.1/443' && echo connected",
				"direct to a host": "timeout 5 bash -c 'exec 3<>/dev/tcp/" + hosts[0] + "/443' && echo connected",
			} {
				code, stdout, stderr, execErr := docker.Exec(ctx, cid, []string{"/bin/sh", "-c", script}, "/")
				if execErr != nil {
					t.Fatalf("%s: %v", name, execErr)
				}
				switch name {
				case "interfaces":
					if strings.Join(strings.Fields(stdout), " ") != "lo" {
						t.Errorf("interfaces %q, want lo alone", stdout)
					}
				default:
					if code == 0 || strings.Contains(stdout, "connected") {
						t.Errorf("%s from the sandbox connected: %s %s", name, stdout, stderr)
					}
				}
			}
			profile, _ := harness.Lookup(agent)
			t.Logf("%s %s: calls through egress.sock %v", agent, profile.ACPInstall.Version, seen)
		})
	}
}
