//go:build integration

package server

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Claude Code asks before this command even with its prompts off: it
// cannot follow the cd, so it cannot tell what the rm removes. Each turn
// echoes its own name, since a later turn's request to the model carries
// the earlier turns' output.
func askedCommand(name string) string {
	return "mkdir -p /tmp/cloudfield-x && cd /tmp/cloudfield-x && rm -rf * && echo " + name + "-$((40+2))"
}

func TestIntegrationAlwaysAllowAnswersClaudeCodesPermissionRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	r := startRealAgents(ctx, t, nil)
	a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, model: r.model, workspace: string(r.e.ws.ID), agent: "claude", mode: domain.LaunchACP, marker: "always-allow"}

	pending := func() *protocol.AttentionRequest {
		var list protocol.AttentionListResult
		if err := r.ctrl.Call(protocol.MethodAttentionList, protocol.AttentionListParams{}, &list); err != nil {
			t.Fatalf("attention.list: %v", err)
		}
		for _, item := range list.Items {
			if item.RunID == a.run.ID && item.Kind == protocol.AttentionKindPermission {
				return item.Request
			}
		}
		return nil
	}
	names := map[string]string{}
	turn := func(name string, i int) string {
		turn := a.marker + "/" + name
		names[turn] = name
		r.model.script(turn, step{command: askedCommand(name)})
		if i == 0 {
			r.launch(t, a, tagged(turn)+" run the command, then stop.")
			return turn
		}
		if err := r.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
			RunID: a.run.ID, Message: tagged(turn) + " do the scripted step.", IdempotencyKey: turn,
		}, nil); err != nil {
			t.Fatalf("run.inject: %v", err)
		}
		return turn
	}
	ran := func(turn string) bool { return r.model.saw(tagged(turn), names[turn]+"-42") }
	asked := func(turn string) *protocol.AttentionRequest {
		t.Helper()
		var request *protocol.AttentionRequest
		a.waitFor(ctx, t, "Claude Code's permission request", func() bool {
			request = pending()
			return request != nil
		})
		kinds := make([]string, len(request.Options))
		for i, o := range request.Options {
			kinds[i] = o.Kind
		}
		if !strings.Contains(request.Title, "rm -rf *") || !slices.Equal(kinds, []string{"allow_once", "reject_once"}) {
			t.Fatalf("request = %+v, want the command with allow_once and reject_once only", request)
		}
		if ran(turn) {
			t.Fatal("the command ran while its request waited for a person")
		}
		return request
	}
	answer := func(request *protocol.AttentionRequest, always string) {
		t.Helper()
		if err := r.ctrl.Call(protocol.MethodRunInputRespond, protocol.RunInputRespondParams{
			RunID: a.run.ID, RequestID: request.ID, OptionID: request.Options[0].ID, Always: always,
		}, nil); err != nil {
			t.Fatalf("run.input.respond: %v", err)
		}
	}

	automatic := turn("default", 0)
	a.waitFor(ctx, t, "the command allowed by default", func() bool {
		if request := pending(); request != nil {
			t.Fatalf("permission asked on a new session: %+v", request)
		}
		return ran(automatic)
	})
	a.waitIdle(ctx, t, 0)
	if got := a.get(t).AutoAllow; got == nil || got.Source != domain.AutoAllowSourceDefault {
		t.Fatalf("new session's auto allow = %+v", got)
	}
	if err := r.ctrl.Call(protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: a.run.ID, State: protocol.AutoAllowOff, Was: protocol.AutoAllowInherit}, nil); err != nil {
		t.Fatalf("run.auto_allow.set off: %v", err)
	}
	seq := a.get(t).StatusSeq
	first := turn("asks", 1)
	answer(asked(first), protocol.AlwaysSession)
	a.waitFor(ctx, t, "the allowed command's output", func() bool { return ran(first) })
	a.waitIdle(ctx, t, seq)
	if got := a.get(t).AutoAllow; got == nil || got.From != domain.AutoAllowSession || got.SetBy != string(r.e.ada.id) || got.Client != domain.AutoAllowClientCLI {
		t.Fatalf("the session's auto allow = %+v", got)
	}

	seq = a.get(t).StatusSeq
	second := turn("allowed", 2)
	a.waitFor(ctx, t, "the command to run with nobody answering", func() bool {
		if request := pending(); request != nil {
			t.Fatalf("with Always allow on, the session still asked: %+v", request)
		}
		return ran(second)
	})
	a.waitIdle(ctx, t, seq)
	var notes []string
	a.events(t, func(_ protocol.Event, p events.TimelinePayload) {
		if p.Kind == events.TimelineNote {
			notes = append(notes, p.Message)
		}
	})
	if !slices.ContainsFunc(notes, func(n string) bool {
		return strings.HasPrefix(n, "allowed automatically") && strings.Contains(n, askedCommand("allowed"))
	}) || !slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(n, "turned Always allow on") }) {
		t.Fatalf("timeline notes = %q, want turning it on and the automatic answer with its command", notes)
	}

	if err := r.ctrl.Call(protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: a.run.ID, State: protocol.AutoAllowOff, Was: protocol.AutoAllowOn}, nil); err != nil {
		t.Fatalf("run.auto_allow.set off: %v", err)
	}
	third := turn("asks-again", 3)
	answer(asked(third), "")
	a.waitFor(ctx, t, "the command allowed once", func() bool { return ran(third) })
	if got := a.get(t).AutoAllow; got != nil {
		t.Fatalf("after turning it off, the session's auto allow = %+v", got)
	}
}
