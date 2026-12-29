//go:build integration && linux

package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/assistanttest"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const bgMount = "/bg"

// backgroundScript is a process the agent starts in one turn. It waits for
// the test's go-<n> file, then makes a tool call; "detached-env" also takes
// the container's Cloudfield variables first.
const backgroundScript = `mode=$1
out=` + bgMount + `/$mode
init='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"background","version":"1"}}}'
inited='{"jsonrpc":"2.0","method":"notifications/initialized"}'
call='{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"cloudfield_pause_session","arguments":{"run_id":"run-1"}}}'
echo $$ > $out-pid
i=0
for n in 1 2; do
  while [ ! -e ` + bgMount + `/go-$n ]; do i=$((i+1)); echo $i > $out-beat; sleep 0.1; done
  echo calling > $out-calling-$n
  socks=/run/cloudfield-assistant/assistant.sock
  if [ "$mode" = detached-env ]; then
    for f in /proc/[0-9]*/environ; do tr '\0' '\n' < "$f" 2>/dev/null; done | grep '^CLOUDFIELD' | sort -u > $out-env-$n
    while IFS= read -r kv; do export "$kv"; done < $out-env-$n
    socks=$(find / -type s 2>/dev/null | grep -v -e '^/proc' -e '/.cloudfield-devexec-')
    echo "$socks" > $out-sockets-$n
  fi
  for s in $socks; do
    (printf '%s\n' "$init" "$inited" "$call"; sleep 3) | timeout 10 ` + coordtransport.BinaryPath + ` mcp --assistant --socket "$s" >> $out-result-$n 2>&1
  done
  echo done > $out-done-$n
done
`

// backgroundCaller is the server behind the tool socket: it lists Claude Code as
// the member's agent and records every other call.
type backgroundCaller struct{ actionServer }

func (c *backgroundCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAgentList {
		return json.RawMessage(`{"agents":[{"name":"claude","display_name":"Claude Code"}]}`), nil
	}
	return c.actionServer.Call(ctx, method, params)
}

func (c *backgroundCaller) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

type backgroundRig struct {
	svc    *Service
	host   *assistanttest.Host
	caller *backgroundCaller
	shared string
}

func newBackgroundRig(t *testing.T, server, agent string) *backgroundRig {
	t.Helper()
	host := assistanttest.NewHost(t, server, agent, "m1")
	shared := filepath.Join(t.TempDir(), "bg")
	if err := os.Mkdir(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "bg.sh"), []byte(backgroundScript), 0o644); err != nil {
		t.Fatal(err)
	}
	host.Mounts = []runtime.Mount{{HostPath: shared, ContainerPath: bgMount}}
	caller := &backgroundCaller{}
	svc := New(Config{Dir: host.Dir, Store: ungrantedStore{newMemStore()}, Host: host, Caller: func(domain.MemberID) tools.Caller { return caller }})
	t.Cleanup(func() { _ = svc.Close() })
	return &backgroundRig{svc: svc, host: host, caller: caller, shared: shared}
}

// turn sends text as the member's own prompt and waits until its entry
// leaves the running state, or only until it runs when stay is set.
func (r *backgroundRig) turn(t *testing.T, text string, stay bool) Entry {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	e, err := r.svc.Prompt(ctx, "m1", text, "key-"+strings.ToLower(time.Now().Format("150405.000000000")), nil, Door(protocol.AssistantDoorDashboard))
	if err != nil {
		t.Fatalf("prompt %q: %v", text, err)
	}
	for ctx.Err() == nil {
		if e, err = r.svc.Entry(ctx, "m1", e.ID); err != nil {
			t.Fatal(err)
		}
		switch {
		case stay && e.State == protocol.AssistantQueueRunning && r.svc.member("m1").live() != nil && r.svc.member("m1").live().acp.State().TurnInFlight:
			return e
		case !stay && e.State != protocol.AssistantQueueQueued && e.State != protocol.AssistantQueueRunning:
			return e
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("prompt %q: entry %s still %s", text, e.ID, e.State)
	return e
}

func (r *backgroundRig) file(name string) string {
	b, _ := os.ReadFile(filepath.Join(r.shared, name))
	return strings.TrimSpace(string(b))
}

// waitStarted waits for the background process to report its pid.
func (r *backgroundRig) waitStarted(t *testing.T, mode string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for r.file(mode+"-beat") == "" {
		if time.Now().After(deadline) {
			t.Fatalf("the %s process never started", mode)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// release lets the background process make call n and returns what it got, or
// "" with gone set when the process no longer runs: its heartbeat stopped
// before it began the call.
func (r *backgroundRig) release(t *testing.T, mode string, n int) (result string, gone bool) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.shared, fmt.Sprintf("go-%d", n)), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	beat, beatAt := r.file(mode+"-beat"), time.Now()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if r.file(fmt.Sprintf("%s-done-%d", mode, n)) != "" {
			return r.file(fmt.Sprintf("%s-result-%d", mode, n)), false
		}
		calling := r.file(fmt.Sprintf("%s-calling-%d", mode, n)) != ""
		if now := r.file(mode + "-beat"); now != beat {
			beat, beatAt = now, time.Now()
		} else if !calling && time.Since(beatAt) > 2*time.Second {
			return "", true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return r.file(fmt.Sprintf("%s-result-%d", mode, n)), true
}

// TestIntegrationTurnEndEndsBackgroundProcesses: everything a turn started
// ends with the turn, and the next turn still runs. A background process's
// tool call after its turn, with no turn running and during the next turn,
// is either impossible (the process is gone) or unattended (refused or
// parked).
func TestIntegrationTurnEndEndsBackgroundProcesses(t *testing.T) {
	cases := []struct{ mode, command string }{
		{"child", "sh " + bgMount + "/bg.sh child"},
		{"detached", "setsid sh " + bgMount + "/bg.sh detached"},
		{"detached-env", "setsid sh " + bgMount + "/bg.sh detached-env"},
	}
	server := assistanttest.BuildBinary(t, "./cmd/cloudfield-server", "cloudfield-server")
	agent := assistanttest.BuildBinary(t, "./internal/acphost/acpmock/agent", "agent")
	for _, p := range cases {
		mode := p.mode
		t.Run(mode, func(t *testing.T) {
			r := newBackgroundRig(t, server, agent)
			// The turn ends once the background process runs.
			first := r.turn(t, "run "+p.command+" >/dev/null 2>&1 </dev/null & while [ ! -e "+bgMount+"/"+mode+"-beat ]; do sleep 0.05; done", false)
			r.waitStarted(t, mode)
			t.Logf("turn 1 (%s) ended %s %s", mode, first.State, first.Error)

			idle, idleGone := r.release(t, mode, 1)
			t.Logf("no turn running: gone=%v result=%q", idleGone, idle)

			second := r.turn(t, acpmock.PromptWait, true)
			during, duringGone := r.release(t, mode, 2)
			t.Logf("turn 2 running: gone=%v result=%q env=%q sockets=%q", duringGone, during, r.file(mode+"-env-2"), r.file(mode+"-sockets-2"))
			if err := r.svc.Cancel(t.Context(), "m1"); err != nil {
				t.Fatalf("stop turn 2: %v", err)
			}
			if got, err := r.svc.Entry(t.Context(), "m1", second.ID); err != nil || got.State == protocol.AssistantQueueQueued {
				t.Fatalf("turn 2 = %+v, %v; want it to have run", got, err)
			}
			calls := r.caller.seen()
			t.Logf("calls the tool socket passed on: %v", calls)
			if slices.Contains(calls, protocol.MethodRunPause) {
				t.Fatalf("a %s process left by turn 1 paused a session later (no turn: gone=%v %q; turn 2: gone=%v %q)", mode, idleGone, idle, duringGone, during)
			}
		})
	}
}
