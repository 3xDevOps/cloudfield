//go:build integration

package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A running Standard Claude Code and a running Standard Codex, each on the
// mock model, are handed the notice of a memory kill in their own turn: a
// command of the turn fills the session's memory, the turn goes on with
// short commands, and a model request carries the inbox line within 35
// seconds, at the server's default 30-second check. Neither agent runs
// status or inbox for it.
func TestIntegrationALimitNoticeReachesRunningAgents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	// The agents' cases run in parallel, after this function returns.
	t.Cleanup(cancel)
	r := startRealAgents(ctx, t, func(cfg *Config) {
		cfg.LimitNotices = true
		cfg.RunMemoryBytes = 2 << 30
	})
	announced, _, _ := strings.Cut(protocol.CoordInboxContext(1), ".")
	for _, ag := range r.agents()[:2] {
		t.Run(ag.name, func(t *testing.T) {
			t.Parallel()
			a := &realAgentRun{srv: r.srv, ctrl: ag.ctrl, ssh: ag.ssh, model: r.model, workspace: string(r.e.ws.ID), agent: ag.harness, mode: domain.LaunchTUI, marker: "limit-notice-" + ag.name}
			turn := a.marker + "/fill"
			steps := []step{{command: "tail /dev/zero; echo filled-$((40+2))"}}
			for range 25 {
				steps = append(steps, step{command: "sleep 2; echo aether-$((40+2))"})
			}
			r.model.script(turn, steps...)
			r.launch(t, a, tagged(turn)+" run the commands, then stop.")

			a.waitFor(ctx, t, "the end of the command that fills memory", func() bool { return r.model.saw(tagged(turn), "filled-42") })
			killed := time.Now()
			if r.model.saw(tagged(turn), announced) {
				t.Fatal("the model was handed an inbox line before the kill")
			}
			a.waitFor(ctx, t, "a model request carrying the notice's inbox line", func() bool { return r.model.saw(tagged(turn), announced) })
			took := time.Since(killed)
			t.Logf("%s was handed the notice %s after its command was killed", ag.name, took.Round(time.Millisecond))
			if took > 35*time.Second {
				t.Errorf("%s was handed the notice %s after the kill; want within 35s", ag.name, took)
			}
		})
	}
}
