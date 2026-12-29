package scheduler

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestScreenReadsWakeNoReleasedSandbox: every method the assistant's
// screens op calls, called by a member on a session whose sandbox was
// released, leaves it released.
func TestScreenReadsWakeNoReleasedSandbox(t *testing.T) {
	t.Parallel()
	i := slices.IndexFunc(ops.Ops, func(o ops.Op) bool { return o.Name == "cloudfield_session_screens" })
	if i < 0 {
		t.Fatal("no cloudfield_session_screens op")
	}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.RunReleaseAfter = time.Hour
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.Control = control.New(control.Config{})
	})
	run := e.idleSession(t)
	if err := e.sched.Release(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	e.waitReleased(t, run.ID)
	id := protocol.DevRunParams{RunID: string(run.ID)}
	terminal := protocol.DevTerminalTarget{DevRunParams: id, TerminalID: "shell", Incarnation: "one"}
	page := protocol.DevBrowserPageTarget{DevBrowserTarget: protocol.DevBrowserTarget{DevRunParams: id, SessionID: "s"}, PageID: "p", PageRevision: 1}
	params := map[string]any{
		protocol.MethodDevTerminalList:   protocol.DevTerminalListParams{DevRunParams: id},
		protocol.MethodDevTerminalOutput: protocol.DevTerminalOutputParams{DevTerminalTarget: terminal},
		protocol.MethodDevTerminalScreen: protocol.DevTerminalScreenParams{DevTerminalTarget: terminal},
		protocol.MethodDevTerminalWait:   protocol.DevTerminalWaitParams{DevTerminalTarget: terminal, Exit: true, TimeoutMS: 10},
		protocol.MethodDevBrowserStatus:  protocol.DevBrowserStatusParams{DevRunParams: id},
		protocol.MethodDevBrowserPages:   protocol.DevBrowserPagesParams{DevBrowserTarget: page.DevBrowserTarget},
		protocol.MethodDevBrowserConsole: protocol.DevBrowserConsoleParams{DevBrowserPageTarget: page},
		protocol.MethodDevBrowserNetwork: protocol.DevBrowserNetworkParams{DevBrowserPageTarget: page},
		protocol.MethodDevControlStatus:  protocol.DevControlStatusParams{DevRunParams: id, Surface: protocol.DevSurface{Kind: "terminal", ID: "shell", Incarnation: "one"}},
		protocol.MethodDevPortList:       protocol.DevPortListParams{DevRunParams: id},
	}
	member := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	for _, method := range ops.Ops[i].Methods {
		p, ok := params[method]
		if !ok {
			t.Fatalf("no params for %s", method)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = e.sched.CallDevelopment(t.Context(), run.ID, member, method, raw, func() error { return nil })
		row, err := e.db.GetRun(t.Context(), run.ID)
		if err != nil || row.SandboxReleasedAt == nil || e.sched.Sandbox(run.ID).State != protocol.SandboxNone || e.rt.byName(string(run.ID)) != nil {
			t.Fatalf("after %s: row %+v, %v, sandbox %+v; want the sandbox still released", method, row, err, e.sched.Sandbox(run.ID))
		}
	}
	if got, err := e.db.GetRun(t.Context(), run.ID); err != nil || got.Status != domain.RunNeedsAttention {
		t.Fatalf("session after the reads = %+v, %v; want it open and unchanged", got, err)
	}
}
