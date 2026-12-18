package sshd

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type sizeAnswer struct {
	run     domain.RunID
	request string
	member  domain.MemberID
	allow   bool
}

type fakeSizes struct{ answers []sizeAnswer }

func (f *fakeSizes) AnswerSizeRequest(_ context.Context, run domain.RunID, request string, member domain.MemberID, allow bool) error {
	f.answers = append(f.answers, sizeAnswer{run, request, member, allow})
	return nil
}

func TestASizeRequestIsListedForItsMemberAndAnsweredByAPerson(t *testing.T) {
	sizes := &fakeSizes{}
	e := newTestEnv(t, func(cfg *Config) { cfg.Sizes = sizes })
	_, admin := addMember(t, e, "Root", domain.RoleSuperAdmin, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "build the app", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	const body = "From base (8 vCPUs, 16 GiB) to mem-32 (8 vCPUs, 32 GiB).\nThese stop:\n- Terminal build, running"
	request := domain.RunInputRequest{
		ID: "size-szo-1-" + string(e.member.ID), SessionID: domain.SizeSessionID, Kind: "permission",
		Title: "This session's agent asks to restart this session's sandbox at another size.", Body: body, For: e.member.ID,
	}
	opened := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	e.runs.mu.Lock()
	e.runs.sudo = map[domain.RunID][]domain.RunInputRequest{run.ID: {request}}
	e.runs.opened = map[domain.RunID]map[domain.RunInputRequest]time.Time{run.ID: {request: opened}}
	e.runs.mu.Unlock()

	item, listed := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[run.ID]
	r := item.Request
	if !listed || item.Kind != protocol.AttentionKindPermission || item.Since != "2026-12-18T09:00:00Z" || r == nil || !r.Carry ||
		r.ID != request.ID || r.Title != request.Title || r.Body != body ||
		len(r.Options) != 2 || r.Options[0] != (protocol.AttentionOption{ID: domain.SudoAllow, Label: "Allow", Kind: "allow_once"}) ||
		r.Options[1] != (protocol.AttentionOption{ID: domain.SudoDeny, Label: "Not now", Kind: "reject_once"}) {
		t.Fatalf("its member's item: listed %v, %+v request %+v", listed, item, r)
	}
	if got, listed := attentionItems(t, e, admin.ID, protocol.AttentionListParams{})[run.ID]; listed {
		t.Fatalf("an admin it does not ask is shown %+v", got)
	}

	answer := protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: request.ID, OptionID: domain.SudoDeny}
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunInputRespond, answer); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("the Assistant's answer: %v", perr)
	}
	always := answer
	always.Always = protocol.AlwaysSession
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunInputRespond, always); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("an always answer: %v", perr)
	}
	if len(sizes.answers) != 0 {
		t.Fatalf("refused answers were recorded: %+v", sizes.answers)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunInputRespond, answer); perr != nil {
		t.Fatalf("its member's answer: %v", perr)
	}
	if len(sizes.answers) != 1 || sizes.answers[0] != (sizeAnswer{run.ID, request.ID, e.member.ID, false}) {
		t.Fatalf("recorded %+v", sizes.answers)
	}
}
