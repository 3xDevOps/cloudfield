package scheduler

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

type fakeAssistantEgress struct {
	mu     sync.Mutex
	served []string
	open   int
	err    error
}

func (f *fakeAssistantEgress) ServeAssistant(dir string, member domain.MemberID, agent string) (io.Closer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.served = append(f.served, dir+" "+string(member)+" "+agent)
	f.open++
	return closerFunc(func() error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.open--
		return nil
	}), nil
}

type closerFunc func() error

func (c closerFunc) Close() error { return c() }

func TestAssistantContainerIsOfflineWithTheSandboxOn(t *testing.T) {
	t.Parallel()
	for _, sandbox := range []bool{false, true} {
		assistantDir := assistantTempDir(t)
		proxy := &fakeAssistantEgress{}
		e := newTestEnv(t, func(c *Config) {
			c.ServerBinary = fakeServerBinary(t, "current build")
			c.AssistantDir = assistantDir
			c.AssistantSandbox = sandbox
			c.AssistantEgress = proxy
		})
		withCoordination(t, e)
		if _, err := e.sched.StartAssistantLogin(t.Context(), e.member.ID, "codex", 100, 30); err != nil {
			t.Fatal(err)
		}
		cid, err := e.rt.FindByCreationKey(t.Context(), assistantCreationKey(e.member.ID))
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.rt.get(cid)
		if err != nil {
			t.Fatal(err)
		}
		spec := c.spec
		if !sandbox {
			if spec.Offline || !slices.Equal(spec.Command, assistantIdle) || spec.Env["HTTPS_PROXY"] != "" || len(proxy.served) != 0 {
				t.Errorf("sandbox off: offline %v command %v proxy %q served %v; want the container as before", spec.Offline, spec.Command, spec.Env["HTTPS_PROXY"], proxy.served)
			}
			continue
		}
		forward := []string{coordtransport.BinaryPath, "egress-forward", "--listen", "127.0.0.1:3128", "--socket", coordtransport.AssistantMountDir + "/egress.sock"}
		if !spec.Offline || spec.Egress || !slices.Equal(spec.Command, forward) {
			t.Errorf("sandbox on: offline %v egress %v command %v; want offline with %v", spec.Offline, spec.Egress, spec.Command, forward)
		}
		for key, want := range map[string]string{
			"HTTPS_PROXY": "http://127.0.0.1:3128", "https_proxy": "http://127.0.0.1:3128",
			"NODE_USE_ENV_PROXY": "1", "NO_PROXY": "localhost,127.0.0.1,::1",
		} {
			if spec.Env[key] != want {
				t.Errorf("sandbox on: %s = %q, want %q", key, spec.Env[key], want)
			}
		}
		want := AssistantSocketDir(assistantDir, e.member.ID) + " " + string(e.member.ID) + " codex"
		if !slices.Equal(proxy.served, []string{want}) || proxy.open != 1 {
			t.Errorf("served %v (%d open), want one listener %q", proxy.served, proxy.open, want)
		}
		if err = e.sched.RemoveAssistant(t.Context(), e.member.ID); err != nil {
			t.Fatal(err)
		}
		if proxy.open != 0 {
			t.Errorf("RemoveAssistant left %d proxy listeners open", proxy.open)
		}
	}
}

func TestAssistantStartRefusedWhenItsNetworkFails(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		proxy AssistantEgress
		want  string
	}{
		"failing proxy": {&fakeAssistantEgress{err: errors.New("listen: address in use")}, "scheduler: start the Assistant's network: listen: address in use"},
		"no proxy":      {nil, "scheduler: start the Assistant's network: the server has no egress proxy"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t, func(c *Config) {
				c.ServerBinary = fakeServerBinary(t, "current build")
				c.AssistantDir = assistantTempDir(t)
				c.AssistantSandbox = true
				c.AssistantEgress = tc.proxy
			})
			withCoordination(t, e)
			_, err := e.sched.StartAssistantLogin(t.Context(), e.member.ID, "claude", 100, 30)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("start = %v, want %q", err, tc.want)
			}
			if calls := e.rt.execTTYCalls(); len(calls) != 0 {
				t.Errorf("the sign-in ran without its network: %+v", calls)
			}
		})
	}
}

func TestAssistantFirstSignInServesItsNetwork(t *testing.T) {
	t.Parallel()
	assistantDir := assistantTempDir(t)
	e := newTestEnv(t, func(c *Config) {
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = assistantDir
		c.AssistantSandbox = true
		c.AssistantEgress = egress.New(nil, nil, nil)
	})
	withCoordination(t, e)
	if _, err := e.sched.StartAssistantLogin(t.Context(), e.member.ID, "claude", 100, 30); err != nil {
		t.Fatalf("a new member's first sign-in = %v", err)
	}
	if calls := e.rt.execTTYCalls(); len(calls) != 1 {
		t.Fatalf("the sign-in ran %d times, want once", len(calls))
	}
	conn, err := net.Dial("unix", filepath.Join(AssistantSocketDir(assistantDir, e.member.ID), egress.AssistantSocket))
	if err != nil {
		t.Fatalf("the Assistant's proxy socket: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err = io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || !strings.Contains(line, "403") {
		t.Fatalf("the proxy answered %q, %v; want a refusal", line, err)
	}
}

func TestAssistantNetworkClosesWithoutItsContainer(t *testing.T) {
	t.Parallel()
	t.Run("start fails", func(t *testing.T) {
		proxy := &fakeAssistantEgress{}
		e := newTestEnv(t, func(c *Config) {
			c.ServerBinary = fakeServerBinary(t, "current build")
			c.AssistantDir = assistantTempDir(t)
			c.AssistantSandbox = true
			c.AssistantEgress = proxy
		})
		withCoordination(t, e)
		// Creates before the network is served, such as the install's,
		// succeed.
		e.rt.createHook = func() {
			proxy.mu.Lock()
			served := len(proxy.served) > 0
			proxy.mu.Unlock()
			if served {
				e.rt.mu.Lock()
				e.rt.createErr = errors.New("create: no space left on device")
				e.rt.mu.Unlock()
			}
		}
		if _, err := e.sched.StartAssistantLogin(t.Context(), e.member.ID, "claude", 100, 30); err == nil {
			t.Fatal("the sign-in started with no container")
		}
		proxy.mu.Lock()
		defer proxy.mu.Unlock()
		if len(proxy.served) != 1 || proxy.open != 0 {
			t.Fatalf("served %v, %d open; want the listener closed with its failed container", proxy.served, proxy.open)
		}
	})
	t.Run("scheduler closes", func(t *testing.T) {
		proxy := &fakeAssistantEgress{}
		e := newTestEnv(t, func(c *Config) {
			c.ServerBinary = fakeServerBinary(t, "current build")
			c.AssistantDir = assistantTempDir(t)
			c.AssistantSandbox = true
			c.AssistantEgress = proxy
		})
		withCoordination(t, e)
		if _, err := e.sched.StartAssistantLogin(t.Context(), e.member.ID, "claude", 100, 30); err != nil {
			t.Fatal(err)
		}
		_ = e.sched.Close()
		proxy.mu.Lock()
		defer proxy.mu.Unlock()
		if proxy.open != 0 {
			t.Fatalf("%d listeners open after the scheduler closed", proxy.open)
		}
	})
}

func TestAssistantEnvTurnsOffNonessentialTraffic(t *testing.T) {
	t.Parallel()
	assistantDir := assistantTempDir(t)
	e := newTestEnv(t, func(c *Config) {
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = assistantDir
		c.AssistantSandbox = true
		c.AssistantEgress = &fakeAssistantEgress{}
	})
	withCoordination(t, e)
	_, spec, err := e.sched.createAssistantContainer(t.Context(), e.member.ID, assistantCreationKey(e.member.ID))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "ENABLE_CLAUDEAI_MCP_SERVERS": "false"} {
		if spec.Env[key] != want {
			t.Errorf("claude: %s = %q, want %q", key, spec.Env[key], want)
		}
	}

	bin := filepath.Join(AssistantInstallDir(assistantDir, e.member.ID, "codex"), "node_modules", "@openai", "codex-linux-x64", "vendor", "x86_64-unknown-linux-musl", "bin", "codex")
	if err = os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(fakeCodexBinary(t, map[string]any{"models": []any{codexEntry("gpt-5.5"), codexEntry(codexDefaultModel)}}), bin); err != nil {
		t.Fatal(err)
	}
	raw, err := e.sched.codexAssistantConfig(e.member.ID, "gpt-5.5")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Model     string `json:"model"`
		Analytics struct {
			Enabled *bool `json:"enabled"`
		} `json:"analytics"`
		Feedback struct {
			Enabled *bool `json:"enabled"`
		} `json:"feedback"`
		Update *bool `json:"check_for_update_on_startup"`
	}
	if err = json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "gpt-5.5" || cfg.Analytics.Enabled == nil || *cfg.Analytics.Enabled || cfg.Feedback.Enabled == nil || *cfg.Feedback.Enabled || cfg.Update == nil || *cfg.Update {
		t.Errorf("codex: CODEX_CONFIG %s, want the chosen model with analytics, feedback and update checks off", raw)
	}
	if _, err = os.Stat(filepath.Join(assistantDir, string(e.member.ID), "policy", "codex", codexCatalogFile)); err != nil {
		t.Errorf("the catalog entry is not in the member's /etc/codex: %v", err)
	}
}

func TestAssistantLaunchCarriesTheSessionRules(t *testing.T) {
	t.Parallel()
	for _, sandbox := range []bool{false, true} {
		e := newTestEnv(t, func(c *Config) { c.AssistantSandbox = sandbox })
		claude, err := e.sched.AssistantAdapter("claude")
		if err != nil {
			t.Fatal(err)
		}
		codex, err := e.sched.AssistantAdapter("codex")
		if err != nil {
			t.Fatal(err)
		}
		if !sandbox {
			if claude.ClaudeOptions != nil || codex.QuestionRefusal != "" || codex.SessionTitle != "" {
				t.Errorf("sandbox off: options %v refusal %q title %q, want none", claude.ClaudeOptions, codex.QuestionRefusal, codex.SessionTitle)
			}
			continue
		}
		b, _ := json.Marshal(claude.ClaudeOptions)
		if string(b) != `{"settingSources":["project"],"settings":{"autoMemoryEnabled":false},"strictMcpConfig":true,"tools":[]}` {
			t.Errorf("claude options %s", b)
		}
		if codex.QuestionRefusal != "Cloudfield answers no question here; ask in your reply instead." || codex.ClaudeOptions != nil || claude.QuestionRefusal != "" {
			t.Errorf("codex refusal %q options %v", codex.QuestionRefusal, codex.ClaudeOptions)
		}
		if codex.SessionTitle != "Cloudfield Assistant" || claude.SessionTitle != "" {
			t.Errorf("codex session title %q, claude %q", codex.SessionTitle, claude.SessionTitle)
		}
	}
}

// TestAssistantStartThatFailsReleasesItsContainer destroys the container a
// start took, and closes its proxy listener, when the adapter's exec cannot
// start.
func TestAssistantStartThatFailsReleasesItsContainer(t *testing.T) {
	t.Parallel()
	assistantDir := assistantTempDir(t)
	rt := newFakeRuntime()
	proxy := &fakeAssistantEgress{}
	e := newTestEnv(t, func(c *Config) {
		c.Runtime = recoverRuntime{fakeRuntime: rt}
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = assistantDir
		c.AssistantSandbox = true
		c.AssistantEgress = proxy
		_, c.AssistantIssuer = newFakeIssuer(t)
	})
	withCoordination(t, e)
	writeHomeFile(t, AssistantHomeDir(assistantDir, e.member.ID), ".claude/.credentials.json", `{"claudeAiOauth":{"accessToken":"synthetic","refreshToken":"alice~0"}}`)
	if err := e.sched.markAssistantSignIn(e.member.ID, "claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.StartAssistantExec(t.Context(), e.member.ID, "claude", "", runtime.ExecSpec{CreationKey: "assistant-test"}, nil); err == nil {
		t.Fatal("the start succeeded with an exec that cannot start")
	}
	if len(proxy.served) != 1 {
		t.Fatalf("served %v, want the start to have opened one listener", proxy.served)
	}
	if cid, err := rt.FindByCreationKey(t.Context(), assistantCreationKey(e.member.ID)); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("the start left container %s (%v)", cid, err)
	}
	if proxy.open != 0 {
		t.Errorf("the start left %d proxy listeners open", proxy.open)
	}
}

// TestAssistantNetworkRefusedOnceTheSchedulerCloses closes a listener that
// opens after Close drained them, and refuses the start.
func TestAssistantNetworkRefusedOnceTheSchedulerCloses(t *testing.T) {
	t.Parallel()
	proxy := &fakeAssistantEgress{}
	e := newTestEnv(t, func(c *Config) {
		c.AssistantDir = assistantTempDir(t)
		c.AssistantSandbox = true
		c.AssistantEgress = proxy
	})
	e.sched.mu.Lock()
	e.sched.superCancel()
	e.sched.mu.Unlock()
	if err := e.sched.closeAssistantNetworks(); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.serveAssistantNetwork(e.member.ID, "claude"); err == nil {
		t.Fatal("a listener opened after Close began")
	}
	if proxy.open != 0 {
		t.Errorf("%d proxy listeners open after Close", proxy.open)
	}
}
