package sshd

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type sizeAnswer struct {
	run     domain.RunID
	request string
	member  domain.MemberID
	allow   bool
}

type sizeAskOf struct {
	run          domain.RunID
	asker        domain.MemberID
	size, reason string
}

type fakeSizes struct {
	answers []sizeAnswer
	asks    []sizeAskOf
}

func (f *fakeSizes) SetRunSize(_ context.Context, run domain.RunID, asker domain.MemberID, size, reason string) (protocol.RunSizeSetResult, error) {
	f.asks = append(f.asks, sizeAskOf{run, asker, size, reason})
	return protocol.RunSizeSetResult{Outcome: "accepted", Stops: []string{"Terminal build, running"}}, nil
}

func (f *fakeSizes) AnswerSizeRequest(_ context.Context, run domain.RunID, request string, member domain.MemberID, allow bool) error {
	f.answers = append(f.answers, sizeAnswer{run, request, member, allow})
	return nil
}

func TestSizeInputSummary(t *testing.T) {
	in := domain.RunInputRequest{ID: "size-item", SessionID: domain.SizeSessionID, Body: "details", Kind: "permission", For: "owner"}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err = json.Unmarshal(raw, &fields); err != nil || fields["body"] != nil {
		t.Fatalf("summary includes impact text or failed to decode: %v", err)
	}
	r := &attentionRun{run: &domain.Run{ID: "session"}, carry: []carryRequest{{input: in}}}
	if got := carryItems(r, attentionViewer{id: in.For, person: true}); len(got) != 0 {
		t.Fatal("offered a decision without a title")
	}
	r.carry[0].input.Title = "Restart this session to change its size?"
	if got := carryItems(r, attentionViewer{id: in.For}); len(got) != 0 {
		t.Fatal("offered a decision to an automated reader")
	}
}

func TestASizeRequestIsListedForItsMemberAndAnsweredByAPerson(t *testing.T) {
	sizes := &fakeSizes{}
	e := newTestEnv(t, func(cfg *Config) { cfg.Sizes = sizes })
	_, admin := addMember(t, e, "Root", domain.RoleSuperAdmin, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "build the app", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	const body = "Running commands will stop. Your files and conversation will stay.\nFrom base (8 vCPUs, 16 GiB) to mem-32 (8 vCPUs, 32 GiB).\nThese stop:\n- Terminal build, running"
	request := domain.RunInputRequest{
		ID: "size-szo-1-" + string(e.member.ID), SessionID: domain.SizeSessionID, Kind: "permission",
		Title: "Restart this session to change its size?", Body: body, For: e.member.ID,
	}
	opened := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	e.runs.mu.Lock()
	e.runs.sudo = map[domain.RunID][]domain.RunInputRequest{run.ID: {request}}
	e.runs.opened = map[domain.RunID]map[domain.RunInputRequest]time.Time{run.ID: {request: opened}}
	e.runs.mu.Unlock()

	item, listed := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[run.ID]
	r := item.Request
	if !listed || item.Kind != protocol.AttentionKindPermission || item.Since != "2026-12-18T09:00:00Z" || r == nil || !r.Carry ||
		r.ID != request.ID || r.Title != request.Title || r.Body != body || r.CarryKind != "size" ||
		len(r.Options) != 2 || r.Options[0] != (protocol.AttentionOption{ID: domain.SudoAllow, Label: "Restart", Kind: "restart_once"}) ||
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
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "Slack",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	raw, perr := connector.Call(t.Context(), protocol.MethodAttentionList, repoParams(t, protocol.AttentionListParams{WorkspaceID: string(e.ws.ID)}))
	if perr != nil {
		t.Fatal(perr)
	}
	var list protocol.AttentionListResult
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	for _, it := range list.Items {
		if it.Request != nil && it.Request.ID == request.ID {
			t.Fatal("the connector listed a restart card")
		}
	}
	for _, option := range []string{domain.SudoAllow, domain.SudoDeny} {
		reply := answer
		reply.OptionID = option
		if _, perr := connector.Call(t.Context(), protocol.MethodRunInputRespond, repoParams(t, reply)); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("connector answer %s: %v", option, perr)
		}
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

// run.size.request is off on a server with no sizes; with them it takes
// the ask of a person who may steer the session, as that person, and of
// nobody else.
func TestAPersonWhoMaySteerAsksForASize(t *testing.T) {
	params := func(run *domain.Run) protocol.RunSizeRequestParams {
		return protocol.RunSizeRequestParams{RunID: string(run.ID), Size: "mem-32", Reason: "the build is killed at 16 GiB"}
	}
	newRun := func(e *testEnv) *domain.Run {
		run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "build the app", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
		if err := e.store.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		return run
	}

	off := newTestEnv(t, nil)
	if _, perr := callJSON(t, off, off.member.ID, protocol.MethodRunSizeRequest, params(newRun(off))); perr == nil || perr.Code != protocol.CodeUnavailable ||
		perr.Message != "run.size.request: session sizes are not turned on on this server (session-sizes)" {
		t.Fatalf("with no sizes on the server: %v", perr)
	}

	sizes := &fakeSizes{}
	e := newTestEnv(t, func(cfg *Config) { cfg.Sizes = sizes })
	run := newRun(e)
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	if _, perr := callJSON(t, e, viewer.ID, protocol.MethodRunSizeRequest, params(run)); perr == nil {
		t.Fatal("a member who may not steer the session asked for a size")
	}
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunSizeRequest, params(run)); perr == nil {
		t.Fatal("the Assistant asked for a size")
	}
	if len(sizes.asks) != 0 {
		t.Fatalf("refused asks reached the scheduler: %+v", sizes.asks)
	}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodRunSizeRequest, params(run))
	if perr != nil {
		t.Fatalf("its member's ask: %v", perr)
	}
	var got protocol.RunSizeSetResult
	if err := json.Unmarshal(raw, &got); err != nil || got.Outcome != "accepted" || len(got.Stops) != 1 {
		t.Fatalf("the answer = %s, %v", raw, err)
	}
	if len(sizes.asks) != 1 || sizes.asks[0] != (sizeAskOf{run.ID, e.member.ID, "mem-32", "the build is killed at 16 GiB"}) {
		t.Fatalf("the scheduler was asked %+v; want the ask as the person on the connection", sizes.asks)
	}
}
