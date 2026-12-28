package sshd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type interruptedRuns struct {
	RunController
	reads int
	tails int
}

func (r *interruptedRuns) LastInterruption(id domain.RunID, owner bool) *protocol.Interruption {
	r.reads++
	out := &protocol.Interruption{At: "2026-01-01T12:00:00Z", Reason: "VM stopped", Evidence: "kernel line for " + string(id)}
	if owner {
		out.ConsoleUntil = "2026-01-08T12:00:00Z"
	}
	return out
}

func (r *interruptedRuns) RunConsole(id domain.RunID) ([]byte, error) {
	r.tails++
	return []byte("serial for " + string(id) + "\r\n\x1b]52;guest\a\u202e"), nil
}

func TestCarriedSessionConsoleIsOnlyForTheOwnerInPerson(t *testing.T) {
	t.Parallel()
	runs := &interruptedRuns{}
	e := newTestEnv(t, func(c *Config) {
		runs.RunController = c.Runs
		c.Runs = budgetGate{RunController: runs}
	})
	ctx := t.Context()
	e.srv.cfg.Carry = carry.NewService(e.db, &carrytest.Marks{}, nil)
	if _, err := e.db.AdoptCarriedTrees(ctx, e.member.ID, []domain.RunID{e.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatal(err)
	}
	_, admin := addMember(t, e, "Ana", domain.RoleSuperAdmin, false)
	owner := e.srv.Local(e.member.ID)
	id := string(e.run.ID)
	params, err := json.Marshal(protocol.RunIDParams{RunID: id})
	if err != nil {
		t.Fatal(err)
	}
	if raw, perr := owner.Call(ctx, protocol.MethodRunList, json.RawMessage(`{}`)); perr != nil || !strings.Contains(string(raw), id) || runs.reads != 0 {
		t.Fatalf("run.list = %s, %v; read diagnostics %d times", raw, perr, runs.reads)
	}
	for _, c := range []struct {
		who      string
		client   *Local
		evidence bool
	}{
		{"another member in person", e.srv.Local(admin.ID), true},
		{"the owner's Assistant", e.srv.AssistantLocal(e.member.ID), false},
		{"another Assistant", e.srv.AssistantLocal(admin.ID), false},
		{"the owner's connector", e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead}), false},
	} {
		raw, perr := c.client.Call(ctx, protocol.MethodRunGet, params)
		if perr != nil || strings.Contains(string(raw), "kernel line") != c.evidence || strings.Contains(string(raw), "console_until") {
			t.Fatalf("run.get by %s = %s, %v", c.who, raw, perr)
		}
		if _, perr := c.client.Call(ctx, protocol.MethodRunConsole, params); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("run.console by %s: %v", c.who, perr)
		}
	}
	raw, perr := owner.Call(ctx, protocol.MethodRunGet, params)
	var got protocol.RunResult
	if perr != nil || json.Unmarshal(raw, &got) != nil || got.Run.LastInterruption == nil || got.Run.LastInterruption.ConsoleUntil == "" || got.Run.LastInterruption.Evidence != "kernel line for "+id || runs.tails != 0 {
		t.Fatalf("owner run.get = %s, %v; read the console %d times", raw, perr, runs.tails)
	}
	raw, perr = owner.Call(ctx, protocol.MethodRunConsole, params)
	var console protocol.RunConsoleResult
	if perr != nil || json.Unmarshal(raw, &console) != nil || console.Text != "serial for "+id+"\n]52;guest" {
		t.Fatalf("owner run.console = %s, %v", raw, perr)
	}
}
