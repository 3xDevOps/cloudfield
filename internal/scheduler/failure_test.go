package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type failedVM struct{ vmACPRuntime }

const panicLine = "Kernel panic - not syncing: test fault"

func (v failedVM) SandboxFailure(_ context.Context, id runtime.ID, code int) (runtime.Failure, error) {
	if _, err := v.get(id); err != nil || code != 255 {
		return runtime.Failure{}, err
	}
	return runtime.Failure{Reason: "The guest kernel panicked.", Evidence: panicLine, Console: []byte("boot\n" + panicLine)}, nil
}

func TestDeadVMOutranksTheAdapterDisconnect(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, func(cfg *Config) { cfg.Runtime = failedVM{vmACPRuntime{cfg.Runtime.(*acpRuntime)}} })
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	sub := e.subscribe(t)
	rt.byName(string(run.ID)).exitNow(255)
	row := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if !strings.Contains(row.Reason, "kernel panicked") || strings.Contains(row.Reason, panicLine) {
		t.Fatalf("public reason = %q, want the cause without private console text", row.Reason)
	}
	waitItems(t, e.sched, run.ID, "the kernel evidence in chat", noticed("Sandbox stopped", panicLine))
	for {
		msg := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload)
		if strings.Contains(msg.Message, panicLine) {
			if !msg.AgentNamed {
				t.Fatal("guest text was published as trusted server text")
			}
			break
		}
	}
	waitFor(t, "VM removal", func() bool { return rt.byName(string(run.ID)) == nil })
	last := e.sched.LastInterruption(run.ID, true)
	log, err := e.sched.RunConsole(run.ID)
	if last == nil || last.Evidence != panicLine || err != nil || !strings.Contains(string(log), panicLine) {
		t.Fatalf("after removal: last interruption %+v, console %q, %v", last, log, err)
	}
}
