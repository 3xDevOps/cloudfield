package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type fakeCaller struct {
	mu     sync.Mutex
	calls  []string
	params map[string]json.RawMessage
}

func (f *fakeCaller) Call(_ context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	f.mu.Lock()
	f.calls = append(f.calls, method)
	if f.params == nil {
		f.params = map[string]json.RawMessage{}
	}
	f.params[method] = params
	f.mu.Unlock()
	switch method {
	case protocol.MethodRunGet:
		return json.RawMessage(`{"run":{"id":"run-1","title":"Fix login","task":"t","member_id":"m2"}}`), nil
	case protocol.MethodRunList:
		return json.RawMessage(`{"runs":[]}`), nil
	case protocol.MethodWorkspaceGet:
		return json.RawMessage(`{"workspace":{"id":"ws-1","name":"shop"}}`), nil
	case protocol.MethodMemberList:
		return json.RawMessage(`{"members":[{"id":"m1","display_name":"Ada"},{"id":"m2","display_name":"Grace"}]}`), nil
	case protocol.MethodAccountList:
		return json.RawMessage(`{"accounts":[{"id":"m1","display_name":"Ada"},{"id":"m2","display_name":"Grace"}]}`), nil
	case protocol.MethodWorkspaceList:
		return json.RawMessage(`{"workspaces":[{"id":"ws-1","name":"shop"},{"id":"ws-2","name":"web"}]}`), nil
	case protocol.MethodTemplateList:
		return json.RawMessage(`{"templates":[{"name":"triage","harness":"claude","mode":"acp","model":"opus","task":"triage issue {{issue}}\nthen label it","version":"v1"}]}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *fakeCaller) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func start(t *testing.T, confirm Confirmer) (string, *fakeCaller) {
	t.Helper()
	return startAs(t, "m1", confirm)
}

func startAs(t *testing.T, member string, confirm Confirmer) (string, *fakeCaller) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCaller{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- (&Server{Caller: fc, Confirm: confirm, Member: member}).Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return sock, fc
}

func rpcCode(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	return coordtransport.ErrorCode(err)
}

func TestAllowlistAndMemberID(t *testing.T) {
	sock, fc := start(t, nil)
	err := coordtransport.Call(t.Context(), sock, protocol.MethodMemberInvitationCreate, nil, nil)
	if rpcCode(t, err) != protocol.CodeMethodNotFound || !strings.Contains(err.Error(), "run.launch") {
		t.Fatalf("member.invitation.create: %v", err)
	}
	for _, method := range []string{protocol.MethodAssistantSettings, protocol.MethodAssistantConfirm, protocol.MethodAssistantQueueRemove, protocol.MethodMemoryRm} {
		err = coordtransport.Call(t.Context(), sock, method, map[string]any{"auto_approve": true, "confirmation_id": "c", "approve": true}, nil)
		if rpcCode(t, err) != protocol.CodeMethodNotFound {
			t.Fatalf("%s on the tool socket: %v", method, err)
		}
	}
	for _, params := range []map[string]any{{"run_id": "run-1", "member_id": "m2"}, {"run_id": "run-1", "account_member_id": "m2"}} {
		if rpcCode(t, coordtransport.Call(t.Context(), sock, protocol.MethodRunGet, params, nil)) != protocol.CodeInvalidParams {
			t.Fatalf("%v accepted", params)
		}
	}
	err = coordtransport.Call(t.Context(), sock, protocol.MethodRunList, map[string]any{"account_member_id": "m2"}, nil)
	if rpcCode(t, err) != protocol.CodeInvalidParams {
		t.Fatalf("account_member_id on run.list: %v", err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("caller reached: %v", got)
	}
}

// The Assistant holds no control lease, so the socket refuses a call that
// names one before any card or call; the same call without one gets its
// card.
func TestSocketRefusesAControlLease(t *testing.T) {
	var cards atomic.Int32
	sock, fc := start(t, func(context.Context, protocol.AssistantConfirmation) error {
		cards.Add(1)
		return nil
	})
	calls := map[string]map[string]any{
		protocol.MethodRunModeSwitch: {"run_id": "run-1", "mode": "tui"},
		protocol.MethodRunInject:     {"run_id": "run-1", "message": "hi", "idempotency_key": "k"},
		protocol.MethodRunRoomPost:   {"workspace_id": "ws-1", "run_id": "run-1", "kind": "steer_request", "body": "hi", "idempotency_key": "k"},
	}
	for method, params := range calls {
		for _, lease := range []map[string]any{{"control_session_id": "tab-1"}, {"control_generation": 3}} {
			named := maps.Clone(params)
			maps.Copy(named, lease)
			err := coordtransport.Call(t.Context(), sock, method, named, nil)
			if rpcCode(t, err) != protocol.CodeInvalidParams || !strings.Contains(err.Error(), "not accepted from the Assistant") {
				t.Fatalf("%s with %v: %v", method, lease, err)
			}
		}
		if got := fc.called(); len(got) != 0 || cards.Load() != 0 {
			t.Fatalf("%s with a lease reached the caller %v and showed %d cards", method, got, cards.Load())
		}
	}
	for method, params := range calls {
		if err := coordtransport.Call(t.Context(), sock, method, params, nil); err != nil {
			t.Fatalf("%s without a lease: %v", method, err)
		}
	}
	if int(cards.Load()) != len(calls) {
		t.Fatalf("%d cards for %d calls without a lease", cards.Load(), len(calls))
	}
}

// Only a person's own client mentions a teammate, so the socket refuses the
// Assistant's message that does before any card or call.
func TestSocketRefusesAMention(t *testing.T) {
	var cards atomic.Int32
	sock, fc := start(t, func(context.Context, protocol.AssistantConfirmation) error {
		cards.Add(1)
		return nil
	})
	mentions := []protocol.RoomMention{{MemberID: "m2", Length: 3}}
	for method, params := range map[string]any{
		protocol.MethodRunRoomPost: protocol.RunRoomPostParams{WorkspaceID: "ws-1", RunID: "run-1", Kind: protocol.RoomMessageComment, Body: "Ada, look", Mentions: mentions, IdempotencyKey: "k"},
		protocol.MethodRunInject:   protocol.RunInjectParams{RunID: "run-1", Message: "Ada, look", Mentions: mentions, IdempotencyKey: "k"},
	} {
		err := coordtransport.Call(t.Context(), sock, method, params, nil)
		if rpcCode(t, err) != protocol.CodeDenied || !strings.Contains(err.Error(), "only from a person's own client") {
			t.Fatalf("%s: a mention from the Assistant = %v, want it denied", method, err)
		}
	}
	if got := fc.called(); len(got) != 0 || cards.Load() != 0 {
		t.Fatalf("a mention reached the caller %v and showed %d cards", got, cards.Load())
	}
}

func TestReadPassesThrough(t *testing.T) {
	sock, fc := start(t, nil)
	var out protocol.RunListResult
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunList, protocol.RunListParams{ActiveOnly: true}, &out); err != nil {
		t.Fatal(err)
	}
	if got := fc.called(); len(got) != 1 || got[0] != protocol.MethodRunList {
		t.Fatalf("calls: %v", got)
	}
}

func TestConfirmedApproveAndDecline(t *testing.T) {
	var got protocol.AssistantConfirmation
	var verdict error
	sock, fc := startAs(t, "m2", func(_ context.Context, c protocol.AssistantConfirmation) error {
		got = c
		return verdict
	})
	params := protocol.RunIDParams{RunID: "run-1"}

	verdict = errors.New("declined by the member")
	err := coordtransport.Call(t.Context(), sock, protocol.MethodRunKill, params, nil)
	if rpcCode(t, err) != protocol.CodeDenied || !strings.Contains(err.Error(), "declined by the member") {
		t.Fatalf("decline: %v", err)
	}
	if got.Summary != `Stop session run-1 ("Fix login")` || got.Method != protocol.MethodRunKill {
		t.Fatalf("confirmation: %+v", got)
	}
	for _, m := range fc.called() {
		if m == protocol.MethodRunKill {
			t.Fatal("run.kill ran after a decline")
		}
	}

	verdict = nil
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunKill, params, nil); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if calls := fc.called(); calls[len(calls)-1] != protocol.MethodRunKill {
		t.Fatalf("calls: %v", calls)
	}

	if err := coordtransport.Call(t.Context(), sock, protocol.MethodEnvSave, nil, nil); err != nil {
		t.Fatalf("env.save: %v", err)
	}
	if !strings.HasPrefix(got.Summary, "Save your environment") {
		t.Fatalf("env.save summary: %q", got.Summary)
	}
}

func TestDocs(t *testing.T) {
	sock, _ := start(t, nil)
	var list protocol.AssistantDocsResult
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodAssistantDocs, nil, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Topics) == 0 || strings.HasSuffix(list.Topics[0], ".md") {
		t.Fatalf("topics: %v", list.Topics)
	}
	var topic protocol.AssistantDocsResult
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodAssistantDocs, protocol.AssistantDocsParams{Topic: "quickstart"}, &topic); err != nil {
		t.Fatal(err)
	}
	if topic.Text == "" {
		t.Fatal("empty quickstart")
	}
	err := coordtransport.Call(t.Context(), sock, protocol.MethodAssistantDocs, protocol.AssistantDocsParams{Topic: "nope"}, nil)
	if rpcCode(t, err) != protocol.CodeNotFound || !strings.Contains(err.Error(), "quickstart") {
		t.Fatalf("unknown topic: %v", err)
	}
}

func TestRunListFilters(t *testing.T) {
	sock, fc := start(t, nil)
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunList, map[string]any{"member_id": "m2", "active_only": true}, nil); err != nil {
		t.Fatal(err)
	}
	if got := string(fc.params[protocol.MethodRunList]); !strings.Contains(got, `"member_id":"m2"`) {
		t.Fatalf("explicit filter: %s", got)
	}
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunList, map[string]any{"mine": true}, nil); err != nil {
		t.Fatal(err)
	}
	if got := string(fc.params[protocol.MethodRunList]); !strings.Contains(got, `"member_id":"m1"`) || strings.Contains(got, "mine") {
		t.Fatalf("mine: %s", got)
	}
}

func TestConfirmedCallsNameAnotherMembersRun(t *testing.T) {
	var got protocol.AssistantConfirmation
	sock, fc := start(t, func(_ context.Context, c protocol.AssistantConfirmation) error {
		got = c
		return errors.New("no")
	})
	task := strings.Repeat("x", 200)
	err := coordtransport.Call(t.Context(), sock, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Mode: "acp", Task: task}, nil)
	if rpcCode(t, err) != protocol.CodeDenied {
		t.Fatalf("launch: %v", err)
	}
	if want := `Launch claude (acp) in shop, may fall back to accounts shared with you: "` + strings.Repeat("x", 120) + `…"`; got.Summary != want {
		t.Fatalf("launch summary %q, want %q", got.Summary, want)
	}
	err = coordtransport.Call(t.Context(), sock, protocol.MethodRunInject, protocol.RunInjectParams{RunID: "run-1", Message: "hi"}, nil)
	if rpcCode(t, err) != protocol.CodeDenied {
		t.Fatalf("inject: %v", err)
	}
	if want := `Send to session run-1 ("Fix login"), owned by Grace: "hi"`; got.Summary != want || !got.OtherMember || got.OtherOwner != "Grace" {
		t.Fatalf("inject summary %q, owner %q, want %q by Grace", got.Summary, got.OtherOwner, want)
	}
	err = coordtransport.Call(t.Context(), sock, protocol.MethodRunKill, protocol.RunIDParams{RunID: "run-1"}, nil)
	if rpcCode(t, err) != protocol.CodeDenied {
		t.Fatalf("kill: %v", err)
	}
	if want := `Stop session run-1 ("Fix login"), owned by Grace`; got.Summary != want || !got.OtherMember || got.OtherOwner != "Grace" {
		t.Fatalf("kill summary %q, owner %q, want %q by Grace", got.Summary, got.OtherOwner, want)
	}
	for _, m := range fc.called() {
		if m == protocol.MethodRunLaunch || m == protocol.MethodRunInject {
			t.Fatalf("%s ran after a decline", m)
		}
	}
	sock, _ = startAs(t, "m2", func(_ context.Context, c protocol.AssistantConfirmation) error {
		got = c
		return errors.New("no")
	})
	_ = coordtransport.Call(t.Context(), sock, protocol.MethodRunInject, protocol.RunInjectParams{RunID: "run-1", Message: "hi"}, nil)
	if want := `Send to session run-1 ("Fix login"): "hi"`; got.Summary != want || got.OtherMember || got.OtherOwner != "" {
		t.Fatalf("own session summary %q, owner %q, want %q and no other owner", got.Summary, got.OtherOwner, want)
	}
}

func TestDisconnectWithdrawsConfirmation(t *testing.T) {
	asked := make(chan struct{})
	withdrawn := make(chan error, 1)
	sock, fc := start(t, func(ctx context.Context, _ protocol.AssistantConfirmation) error {
		close(asked)
		<-ctx.Done()
		withdrawn <- ctx.Err()
		return ctx.Err()
	})
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := json.Marshal(protocol.Request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: protocol.MethodEnvSave})
	if _, err := conn.Write(append(req, '\n')); err != nil {
		t.Fatal(err)
	}
	<-asked
	_ = conn.Close()
	select {
	case err := <-withdrawn:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("withdrawn with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the confirmation outlived its caller")
	}
	for _, m := range fc.called() {
		if m == protocol.MethodEnvSave {
			t.Fatal("env.save ran for a caller that left")
		}
	}
}

type launchCaller struct {
	fakeCaller
	fail map[string]bool
}

func (c *launchCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if c.fail[method] {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "boom"}
	}
	switch method {
	case protocol.MethodRunLaunch:
		return json.RawMessage(`{"run":{"id":"run-9"}}`), nil
	case protocol.MethodRunRelaunch:
		return json.RawMessage(`{"run":{"id":"run-1"}}`), nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

func TestFollowIsToldOnlyOfSuccessfulLaunchesAndMessages(t *testing.T) {
	var followed []string
	var verdict error
	caller := &launchCaller{fail: map[string]bool{}}
	srv := &Server{
		Caller: caller, Member: "m1",
		Confirm: func(context.Context, protocol.AssistantConfirmation) error { return verdict },
		Follow:  func(_ context.Context, run string) { followed = append(followed, run) },
	}
	call := func(method string, params any) *protocol.Error {
		raw, _ := json.Marshal(params)
		_, perr := srv.dispatch(t.Context(), protocol.Request{Method: method, Params: raw})
		return perr
	}
	launch := protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t"}
	inject := protocol.RunInjectParams{RunID: "run-1", Message: "hi"}

	verdict = errors.New("no")
	_ = call(protocol.MethodRunLaunch, launch)
	_ = call(protocol.MethodRunInject, inject)
	caller.fail[protocol.MethodRunLaunch], caller.fail[protocol.MethodRunInject] = true, true
	verdict = nil
	_ = call(protocol.MethodRunLaunch, launch)
	_ = call(protocol.MethodRunInject, inject)
	if len(followed) != 0 {
		t.Fatalf("followed %v after declines and errors, want none", followed)
	}

	caller.fail = map[string]bool{}
	if perr := call(protocol.MethodRunLaunch, launch); perr != nil {
		t.Fatal(perr)
	}
	if perr := call(protocol.MethodRunInject, inject); perr != nil {
		t.Fatal(perr)
	}
	if perr := call(protocol.MethodRunRelaunch, protocol.RunIDParams{RunID: "run-1"}); perr != nil {
		t.Fatal(perr)
	}
	_ = call(protocol.MethodRunPause, protocol.RunIDParams{RunID: "run-1"})
	if want := []string{"run-9", "run-1", "run-1"}; !slices.Equal(followed, want) {
		t.Fatalf("followed %v, want %v", followed, want)
	}
}

type endedCaller struct {
	fakeCaller
	status, mode string
}

func (c *endedCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodRunGet {
		_, _ = c.fakeCaller.Call(ctx, method, params)
		return json.RawMessage(`{"run":{"id":"run-1","title":"Fix login","member_id":"m1","status":"` + c.status + `","mode":"` + c.mode + `"}}`), nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

// A resume that reopens an ended session starts a sandbox, so the member
// approves it on a card as they do a relaunch; a resume of an open session
// runs at once.
func TestResumeOfAnEndedSessionAsksTheMemberFirst(t *testing.T) {
	var cards, followed []string
	verdict := errors.New("no")
	caller := &endedCaller{status: "running"}
	srv := &Server{
		Caller: caller, Member: "m1",
		Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
			cards = append(cards, c.Summary)
			return verdict
		},
		Follow: func(_ context.Context, run string) { followed = append(followed, run) },
	}
	resume := func(p protocol.RunResumeParams) *protocol.Error {
		raw, _ := json.Marshal(p)
		_, perr := srv.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunResume, Params: raw})
		return perr
	}
	resumed := func() bool { return slices.Contains(caller.called(), protocol.MethodRunResume) }

	if perr := resume(protocol.RunResumeParams{RunID: "run-1"}); perr != nil || len(cards) != 0 || !resumed() {
		t.Fatalf("resume of an open session: %v, cards %q, called %v; want it called with no card", perr, cards, caller.called())
	}

	for _, status := range []domain.RunStatus{domain.RunCompleted, domain.RunMerged, domain.RunAbandoned, domain.RunFailed, domain.RunInterrupted} {
		caller.status, caller.calls, cards = string(status), nil, nil
		if perr := resume(protocol.RunResumeParams{RunID: "run-1"}); perr == nil || perr.Code != protocol.CodeDenied || resumed() ||
			!slices.Equal(cards, []string{`Resume ended session run-1 ("Fix login")`}) {
			t.Fatalf("declined resume of a %s session: %v, cards %q, called %v; want one card and no call", status, perr, cards, caller.called())
		}
	}
	if len(followed) != 0 {
		t.Fatalf("followed %v before any ended session was resumed", followed)
	}

	verdict, cards = nil, nil
	if perr := resume(protocol.RunResumeParams{RunID: "run-1", Detach: true, Login: "work"}); perr != nil || !resumed() ||
		!slices.Equal(cards, []string{`Resume ended session run-1 ("Fix login") on its own, reporting to no parent session on the login "work"`}) ||
		!slices.Equal(followed, []string{"run-1"}) {
		t.Fatalf("approved resume: %v, cards %q, followed %v, called %v", perr, cards, followed, caller.called())
	}

	caller.mode, cards = string(domain.LaunchHeadless), nil
	if perr := resume(protocol.RunResumeParams{RunID: "run-1"}); perr != nil ||
		!slices.Equal(cards, []string{`Resume ended session run-1 ("Fix login") as a Standard session`}) {
		t.Fatalf("resume of an ended Background session: %v, cards %q; want the card to say it comes back as Standard", perr, cards)
	}
}

// The assistant's client waits for a card only on the methods
// coordtransport lists, so a pause or resume that can ask for one is listed.
func TestAPauseOrResumeCallOutlastsItsCard(t *testing.T) {
	for _, method := range []string{protocol.MethodRunPause, protocol.MethodRunResume} {
		if !slices.Contains(coordtransport.ConfirmedMethods, method) {
			t.Errorf("%s can wait for a card, but coordtransport.ConfirmedMethods does not list it: the call gives up before the member decides", method)
		}
	}
}

type sessionCaller struct {
	fakeCaller
	run  string
	fail *protocol.Error
}

func (c *sessionCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodRunGet {
		_, _ = c.fakeCaller.Call(ctx, method, params)
		if c.fail != nil {
			return nil, c.fail
		}
		return json.RawMessage(`{"run":` + c.run + `}`), nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

// The Assistant asks before pausing or resuming another member's session,
// and before resuming a session that has no sandbox, which starts a new
// one; pausing or resuming the member's own session that keeps its sandbox
// runs at once.
func TestPauseAndResumeAskFirstForAnotherMembersSessionOrNoSandbox(t *testing.T) {
	session := func(member, sandbox string) string {
		return `{"id":"run-1","title":"Fix login","member_id":"` + member + `","status":"running","sandbox":` + sandbox + `}`
	}
	awake := `{"state":"awake"}`
	for _, tc := range []struct {
		name, method, run, card string
	}{
		{"pause of the member's own session", protocol.MethodRunPause, session("m1", awake), ""},
		{"resume of the member's own session", protocol.MethodRunResume, session("m1", awake), ""},
		{"pause of another member's session", protocol.MethodRunPause, session("m2", awake), `Pause session run-1 ("Fix login"), owned by Grace`},
		{"resume of another member's session", protocol.MethodRunResume, session("m2", awake), `Resume session run-1 ("Fix login"), owned by Grace`},
		{"resume of a session whose sandbox was released", protocol.MethodRunResume, session("m1", `{"state":"none","released_at":"2026-12-01T10:00:00Z"}`),
			`Resume session run-1 ("Fix login") in a new sandbox`},
		{"resume of a session with no sandbox and no release", protocol.MethodRunResume, session("m1", `{"state":"none"}`),
			`Resume session run-1 ("Fix login") in a new sandbox`},
		{"resume of a session whose sandbox is being released", protocol.MethodRunResume, session("m1", `{"state":"releasing","step":"Saving work"}`),
			`Resume session run-1 ("Fix login") in a new sandbox`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cards []protocol.AssistantConfirmation
			caller := &sessionCaller{run: tc.run}
			srv := &Server{Caller: caller, Member: "m1", Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
				cards = append(cards, c)
				return errors.New("no")
			}}
			raw, _ := json.Marshal(protocol.RunIDParams{RunID: "run-1"})
			_, perr := srv.dispatch(t.Context(), protocol.Request{Method: tc.method, Params: raw})
			ran := slices.Contains(caller.called(), tc.method)
			if tc.card == "" {
				if perr != nil || len(cards) != 0 || !ran {
					t.Fatalf("%v, cards %+v, called %v; want it called with no card", perr, cards, caller.called())
				}
				return
			}
			if perr == nil || perr.Code != protocol.CodeDenied || ran || len(cards) != 1 || cards[0].Summary != tc.card {
				t.Fatalf("declined: %v, cards %+v, called %v; want one card %q and no call", perr, cards, caller.called(), tc.card)
			}
			if other := strings.Contains(tc.card, "owned by"); cards[0].OtherMember != other || other && cards[0].OtherOwner != "Grace" {
				t.Fatalf("card marks another member %v, owner %q", cards[0].OtherMember, cards[0].OtherOwner)
			}
		})
	}
}

// A pause or resume of a session the Assistant cannot read is refused with
// the server's error, before any card or call.
func TestPauseAndResumeOfASessionThatCannotBeReadAreRefused(t *testing.T) {
	for _, method := range []string{protocol.MethodRunPause, protocol.MethodRunResume} {
		t.Run(method, func(t *testing.T) {
			caller := &sessionCaller{fail: &protocol.Error{Code: protocol.CodeNotFound, Message: "run not found: run-1"}}
			srv := &Server{Caller: caller, Member: "m1", Confirm: func(context.Context, protocol.AssistantConfirmation) error {
				t.Error("a card was raised")
				return nil
			}}
			raw, _ := json.Marshal(protocol.RunIDParams{RunID: "run-1"})
			_, perr := srv.dispatch(t.Context(), protocol.Request{Method: method, Params: raw})
			if perr == nil || perr.Code != protocol.CodeNotFound || !strings.Contains(perr.Message, "run not found: run-1") || slices.Contains(caller.called(), method) {
				t.Fatalf("%v, called %v; want the not-found error and no call", perr, caller.called())
			}
		})
	}
}

func TestViewContextIsServedFromTheMembersOwnSnapshot(t *testing.T) {
	fc := &fakeCaller{}
	view := &protocol.AssistantViewContext{Version: 1, Route: protocol.AssistantViewEntry{Name: "run", RunID: "run-1"}}
	s := &Server{Caller: fc, Member: "m1", View: func() protocol.AssistantViewContextResult {
		return protocol.AssistantViewContextResult{ViewContext: view, Connected: true}
	}}
	raw, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodAssistantViewContext})
	var got protocol.AssistantViewContextResult
	if perr != nil || json.Unmarshal(raw, &got) != nil || got.ViewContext.Route.RunID != "run-1" || !got.Connected {
		t.Fatalf("assistant.view_context = %s, %v", raw, perr)
	}
	if calls := fc.called(); len(calls) != 0 {
		t.Fatalf("assistant.view_context reached the control surface: %v", calls)
	}
}

// Prepare passes exactly the account fields through and refuses every other
// member id, which would make the call act for or on another member.
func TestPrepareAccountFields(t *testing.T) {
	for _, c := range []struct {
		method, params string
		ok             bool
	}{
		{protocol.MethodRunLaunch, `{"account_member_id":"m2","fallback_account_member_ids":["m3"]}`, true},
		{protocol.MethodAgentList, `{"account_member_id":"m2"}`, true},
		{protocol.MethodAgentModels, `{"name":"claude","account_member_id":"m2"}`, true},
		{protocol.MethodAccountUsage, `{"account_member_id":"m2"}`, true},
		{protocol.MethodRunList, `{"member_id":"m2"}`, true},
		{protocol.MethodRunLaunch, `{"member_id":"m2"}`, false},
		{protocol.MethodRunGet, `{"account_member_id":"m2"}`, false},
		{protocol.MethodRunList, `{"account_member_id":"m2"}`, false},
		{protocol.MethodTemplateLaunch, `{"account_member_id":"m2"}`, false},
		{protocol.MethodRunLaunch, `{"to_member_id":"m2"}`, false},
		{protocol.MethodRunClose, `{"run_id":"r1","outcome":"abandoned"}`, true},
	} {
		_, err := Prepare("m1", c.method, json.RawMessage(c.params))
		if (err == nil) != c.ok {
			t.Errorf("%s %s = %v, want ok %v", c.method, c.params, err, c.ok)
		}
	}
}

// A discard of a session whose page lists no kept work is refused before
// any card, which would have nothing to name.
func TestADiscardWithNothingKeptRaisesNoCard(t *testing.T) {
	caller := &fakeCaller{}
	cards := 0
	s := &Server{Caller: caller, Member: "m1", Confirm: func(context.Context, protocol.AssistantConfirmation) error {
		cards++
		return nil
	}}
	_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunDiscard, Params: json.RawMessage(`{"run_id":"run-1"}`)})
	if perr == nil || perr.Code != protocol.CodeInvalidState || cards != 0 || slices.Contains(caller.called(), protocol.MethodRunDiscard) {
		t.Fatalf("discard with nothing kept = %v after %d cards, calls %v; want refused before any card", perr, cards, caller.called())
	}
}

// A launch card quotes the task's first line, unescaped.
func TestLaunchCardQuotesTheTaskFirstLine(t *testing.T) {
	var card string
	s := &Server{Caller: &fakeCaller{}, Member: "m1", Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		card = c.Summary
		return nil
	}}
	raw, _ := json.Marshal(protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Mode: "acp", NoFallback: true,
		Task: "Fix the \"login\" bug\n\nSteps:\n1. reproduce"})
	if _, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunLaunch, Params: raw}); perr != nil {
		t.Fatal(perr)
	}
	if want := `Launch claude (acp) in shop, no fallback: "Fix the "login" bug…"`; card != want {
		t.Fatalf("run.launch card = %q, want %q", card, want)
	}
}

// A template launch's card shows the whole task its params fill in and the
// assistant's reason as their own fields, neither sent to the server, and
// the approved launch is pinned to the version the card showed; a launch
// pinned to an older version gets no card.
func TestTemplateLaunchIsPinnedToItsCard(t *testing.T) {
	fc := &fakeCaller{}
	var cards []string
	var card protocol.AssistantConfirmation
	s := &Server{Caller: fc, Member: "m1", Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		cards, card = append(cards, c.Summary), c
		return nil
	}}
	launch := func(method string, params any) *protocol.Error {
		raw, _ := json.Marshal(params)
		_, perr := s.dispatch(t.Context(), protocol.Request{Method: method, Params: raw})
		return perr
	}
	if perr := launch(protocol.MethodTemplateLaunch, map[string]any{"workspace_id": "ws-1", "name": "triage", "params": map[string]string{"issue": "42"},
		"reason": "the member asked to triage 42"}); perr != nil {
		t.Fatal(perr)
	}
	sent, err := protocol.DecodeParams[protocol.TemplateLaunchParams](fc.params[protocol.MethodTemplateLaunch])
	if err != nil || sent.ExpectedVersion != "v1" || sent.Params["issue"] != "42" || !strings.Contains(cards[0], `: "triage issue 42…"`) {
		t.Fatalf("template.launch sent %+v (%v) after card %q, want pinned to v1", sent, err, cards[0])
	}
	if card.Task != "triage issue 42\nthen label it" || card.Reason != "the member asked to triage 42" {
		t.Fatalf("template.launch card task %q, reason %q; want the whole rendered task and the reason", card.Task, card.Reason)
	}
	if raw := string(fc.params[protocol.MethodTemplateLaunch]); strings.Contains(raw, "then label it") || strings.Contains(raw, "reason") {
		t.Fatalf("template.launch reached the server as %s, want neither the card's task nor its reason", raw)
	}
	delete(fc.params, protocol.MethodTemplateLaunch)
	perr := launch(protocol.MethodTemplateLaunch, protocol.TemplateLaunchParams{WorkspaceID: "ws-1", Name: "triage", Params: map[string]string{"issue": "42"},
		ExpectedVersion: "v0"})
	if perr == nil || perr.Code != protocol.CodeConflict || len(cards) != 1 || fc.params[protocol.MethodTemplateLaunch] != nil {
		t.Fatalf("a stale template launch = %v with %d cards, want a conflict and no card", perr, len(cards))
	}
}

// replayCaller answers a replay_only template.launch with the run key
// "k-done" started and refuses any other key.
type replayCaller struct {
	fakeCaller
	launches []string
}

func (c *replayCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method != protocol.MethodTemplateLaunch {
		return c.fakeCaller.Call(ctx, method, params)
	}
	p, _ := protocol.DecodeParams[protocol.TemplateLaunchParams](params)
	c.launches = append(c.launches, fmt.Sprintf("%s replay=%t", p.IdempotencyKey, p.ReplayOnly))
	switch {
	case p.ReplayOnly && p.IdempotencyKey == "k-done":
		return json.RawMessage(`{"run":{"id":"run-first"},"replayed":true}`), nil
	case p.ReplayOnly:
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "template.launch: no session was launched under idempotency_key"}
	}
	return json.RawMessage(`{"run":{"id":"run-new"}}`), nil
}

// A keyed template launch whose run already started returns it without a
// card, even once the template changed; a new key still gets the card and
// its version check.
func TestTemplateLaunchRetryReplaysBeforeTheCard(t *testing.T) {
	caller := &replayCaller{}
	var cards []string
	var followed []string
	s := &Server{Caller: caller, Member: "m1", Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		cards = append(cards, c.Summary)
		return nil
	}, Follow: func(_ context.Context, run string) { followed = append(followed, run) }}
	launch := func(p protocol.TemplateLaunchParams) (json.RawMessage, *protocol.Error) {
		raw, _ := json.Marshal(p)
		result, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodTemplateLaunch, Params: raw})
		return result, perr
	}
	got, perr := launch(protocol.TemplateLaunchParams{WorkspaceID: "ws-1", Name: "triage", Params: map[string]string{"issue": "42"}, ExpectedVersion: "v0",
		IdempotencyKey: "k-done"})
	if perr != nil || !strings.Contains(string(got), "run-first") || len(cards) != 0 || !slices.Equal(followed, []string{"run-first"}) {
		t.Fatalf("retry of a stale launch = %s, %v with %d cards, followed %v; want the first session, no card", got, perr, len(cards), followed)
	}
	if _, perr = launch(protocol.TemplateLaunchParams{WorkspaceID: "ws-1", Name: "triage", Params: map[string]string{"issue": "42"}, ExpectedVersion: "v0",
		IdempotencyKey: "k-new"}); perr == nil || perr.Code != protocol.CodeConflict || len(cards) != 0 {
		t.Fatalf("a new launch of a changed template = %v with %d cards, want a conflict and no card", perr, len(cards))
	}
	got, perr = launch(protocol.TemplateLaunchParams{WorkspaceID: "ws-1", Name: "triage", Params: map[string]string{"issue": "42"}, IdempotencyKey: "k-new"})
	if perr != nil || !strings.Contains(string(got), "run-new") || len(cards) != 1 ||
		!slices.Equal(caller.launches, []string{"k-done replay=true", "k-new replay=true", "k-new replay=true", "k-new replay=false"}) {
		t.Fatalf("a new launch = %s, %v with %d cards, launches %v; want one card, then the launch", got, perr, len(cards), caller.launches)
	}
}

// A member's own name reaches cards bare only when it cannot read as more
// of the card.
func TestAccountOfQuotesNamesThatAreNotPlain(t *testing.T) {
	for name, want := range map[string]string{
		"Grace":                                  "Grace's account",
		"Dana O'Neill-Okafor Jr.":                "Dana O'Neill-Okafor Jr.'s account",
		"Zoë 2":                                  "Zoë 2's account",
		"Grace, no fallback; permission default": `"Grace, no fallback; permission default"'s account`,
		"Grace\nApprove":                         `"Grace\nApprove"'s account`,
		`Grace"`:                                 `"Grace\""'s account`,
	} {
		if got := AccountOf(name); got != want {
			t.Errorf("AccountOf(%q) = %s, want %s", name, got, want)
		}
	}
}

// The member's memory page methods are the dashboard's only: the
// Assistant reaches its memory through its own tools.
func TestMemoryMethodsNotOnToolSocket(t *testing.T) {
	sock, fc := start(t, nil)
	for _, method := range []string{
		protocol.MethodAssistantMemoryList, protocol.MethodAssistantMemoryRead, protocol.MethodAssistantMemoryHistory,
		protocol.MethodAssistantMemoryEdit, protocol.MethodAssistantMemoryForget, protocol.MethodAssistantMemoryShare,
		protocol.MethodAssistantMemoryQuarantineKeep, protocol.MethodAssistantMemoryQuarantineDrop,
		protocol.MethodAssistantMemorySearch, protocol.MethodAssistantMemoryUndo, protocol.MethodAssistantMemoryReview,
	} {
		if err := coordtransport.Call(t.Context(), sock, method, map[string]any{"id": "mem-1"}, nil); rpcCode(t, err) != protocol.CodeMethodNotFound {
			t.Errorf("%s on the tool socket: %v", method, err)
		}
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("caller reached: %v", got)
	}
}
