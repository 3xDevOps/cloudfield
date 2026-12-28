//go:build integration

package server

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// A real OOM can kill the agent instead of its command. Supply only the
// counter here. TestIntegrationAMemoryKillIsAnnouncedAtTheNextToolCall
// exercises the kernel and the real cgroup counters.
type limitNoticeRuntime struct {
	*runtime.Docker
	killed sync.Map // runtime.IDs with one kill
}

const noticeMemoryLimit = 2 << 30

func (r *limitNoticeRuntime) MemoryEvents(_ context.Context, id runtime.ID) (runtime.MemoryEvents, bool, error) {
	events := runtime.MemoryEvents{LimitBytes: noticeMemoryLimit}
	if _, ok := r.killed.Load(id); ok {
		events.OOMKills = 1
	}
	return events, true, nil
}

// A running Standard Claude Code and a running Standard Codex must each
// receive the inbox line in a model request within 35 seconds at the
// default 30-second check. Neither agent runs status or inbox.
func TestIntegrationALimitNoticeReachesRunningAgents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	// The agents' cases run in parallel, after this function returns.
	t.Cleanup(cancel)
	var rt limitNoticeRuntime
	r := startRealAgents(ctx, t, func(cfg *Config) {
		rt.Docker = cfg.Runtime.(*runtime.Docker)
		cfg.Runtime = &rt
		cfg.LimitNotices = true
		cfg.RunMemoryBytes = noticeMemoryLimit
	})
	announced, _, _ := strings.Cut(protocol.CoordInboxContext(1), ".")
	for _, ag := range r.agents()[:2] {
		t.Run(ag.name, func(t *testing.T) {
			t.Parallel()
			a := &realAgentRun{srv: r.srv, ctrl: ag.ctrl, ssh: ag.ssh, model: r.model, workspace: string(r.e.ws.ID), agent: ag.harness, mode: domain.LaunchTUI, marker: "limit-notice-" + ag.name}
			turn := a.marker + "/notice"
			steps := []step{{command: "echo ready-$((40+2))"}}
			for range 25 {
				steps = append(steps, step{command: "sleep 2; echo cloudfield-$((40+2))"})
			}
			r.model.script(turn, steps...)
			r.launch(t, a, tagged(turn)+" run the commands, then stop.")

			a.waitFor(ctx, t, "the first command result", func() bool { return r.model.saw(tagged(turn), "ready-42") })
			live, err := r.srv.srv.sched.ResolveLiveRun(ctx, domain.RunID(a.run.ID), false)
			if err != nil {
				t.Fatal(err)
			}
			if r.model.saw(tagged(turn), announced) {
				t.Fatal("the model was handed an inbox line before the kill")
			}
			killed := time.Now()
			rt.killed.Store(live.ContainerID, true)
			a.waitFor(ctx, t, "a model request carrying the notice's inbox line", func() bool { return r.model.saw(tagged(turn), announced) })
			took := time.Since(killed)
			t.Logf("%s was handed the notice %s after the counter increased", ag.name, took.Round(time.Millisecond))
			if took > 35*time.Second {
				t.Errorf("%s was handed the notice %s after the counter increase; want within 35s", ag.name, took)
			}
		})
	}
}
