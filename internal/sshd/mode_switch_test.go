package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

func (f *fakeRuns) SubscriptionChoices(context.Context, domain.RunID, domain.MemberID) ([]scheduler.Subscription, error) {
	return nil, nil
}

func (f *fakeRuns) SwitchSubscription(_ context.Context, _ domain.RunID, _ domain.MemberID, _ domain.Account, admit func(func() error) error) error {
	return admit(func() error { return nil })
}

func (f *fakeRuns) SwitchMode(_ context.Context, run domain.RunID, actor domain.MemberID, mode domain.LaunchMode, admit func(begin func() error) error) error {
	if err := f.record(fmt.Sprintf("mode.switch:%s:%s:%s", run, actor, mode)); err != nil {
		return err
	}
	return admit(func() error { return f.record(fmt.Sprintf("mode.begin:%s:%s", run, mode)) })
}

func (f *fakeRuns) SwitchHarness(_ context.Context, run domain.RunID, actor domain.MemberID, target string, carry bool, admit func(func() error) error) error {
	return admit(func() error {
		return f.record(fmt.Sprintf("harness.begin:%s:%s:%s:%t", run, actor, target, carry))
	})
}

func (f *fakeRuns) Unwind(_ context.Context, run domain.RunID, actor domain.MemberID, seq int64, undo, files bool, admit func(begin func() error) error) error {
	return admit(func() error { return f.record(fmt.Sprintf("unwind:%s:%s:%d:%t:%t", run, actor, seq, undo, files)) })
}

func (f *fakeRuns) Switching(domain.RunID) domain.LaunchMode { return "" }

func (f *fakeRuns) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(f.calls), func(c string) bool { return c != call }))
}

func TestRunModeSwitchNeedsSteerAndAHeldLease(t *testing.T) {
	e, run := newACPEnv(t)
	switchTo := func(member domain.MemberID, mode string, lease protocol.ACPLease) (json.RawMessage, *protocol.Error) {
		return callJSON(t, e, member, protocol.MethodRunModeSwitch, protocol.RunModeSwitchParams{RunID: string(run.ID), Mode: mode, ACPLease: lease})
	}
	begun := fmt.Sprintf("mode.begin:%s:tui", run.ID)
	if _, perr := switchTo(e.member.ID, "headless", protocol.ACPLease{}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("switch to background: %v", perr)
	}
	_, viewer := addMember(t, e, "Vic", domain.RoleViewer, false)
	if _, perr := switchTo(viewer.ID, "tui", protocol.ACPLease{}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("switch by a viewer: %v", perr)
	}
	raw, perr := switchTo(e.member.ID, "tui", protocol.ACPLease{})
	if perr != nil {
		t.Fatalf("switch while nobody holds control: %v", perr)
	}
	var res protocol.RunResult
	if err := json.Unmarshal(raw, &res); err != nil || res.Run.ID != string(run.ID) {
		t.Fatalf("result %s (%v)", raw, err)
	}
	if got := e.runs.count(begun); got != 1 {
		t.Fatalf("begun %d times, want 1", got)
	}

	writer, ack, err := e.srv.Local(e.member.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "tab-1"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	if _, perr := switchTo(e.member.ID, "tui", protocol.ACPLease{}); perr == nil || perr.Code != protocol.CodeConflict ||
		!strings.Contains(perr.Message, string(e.member.ID)+" holds the session's control") {
		t.Fatalf("switch without the held lease: %v", perr)
	}
	if _, perr := switchTo(e.member.ID, "tui", protocol.ACPLease{ControlSessionID: "tab-2", ControlGeneration: ack.ControlGeneration}); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("switch from another session: %v", perr)
	}
	if _, perr := switchTo(e.member.ID, "tui", protocol.ACPLease{ControlSessionID: "tab-1", ControlGeneration: ack.ControlGeneration}); perr != nil {
		t.Fatalf("switch by the lease holder: %v", perr)
	}
	if got := e.runs.count(begun); got != 2 {
		t.Fatalf("begun %d times, want 2", got)
	}
}

func TestRunHarnessSwitchNeedsOwnerInPersonAndCurrentLease(t *testing.T) {
	e, run := newACPEnv(t)
	const method = protocol.MethodRunHarnessSwitch
	p := protocol.RunHarnessSwitchParams{RunID: string(run.ID), Harness: "claude"}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	_, admin := addMember(t, e, "Alex", domain.RoleAdmin, false)
	for who, caller := range map[string]*Local{
		"another admin": e.srv.Local(admin.ID),
		"assistant":     e.srv.AssistantLocal(e.member.ID),
	} {
		if _, perr := caller.Call(t.Context(), method, raw); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("switch by %s: %v", who, perr)
		}
	}
	owner := e.srv.Local(e.member.ID)
	result, perr := owner.Call(t.Context(), method, raw)
	var res protocol.RunResult
	if perr != nil || json.Unmarshal(result, &res) != nil || res.Run.ID != p.RunID {
		t.Fatalf("switch without a controller: %s, %v", result, perr)
	}
	begun := fmt.Sprintf("harness.begin:%s:%s:claude:", run.ID, e.member.ID)
	if got := e.runs.count(begun + "false"); got != 1 {
		t.Fatalf("switches without sending prior context = %d, want 1", got)
	}
	writer, ack, err := owner.ACP(t.Context(), protocol.ACPStreamRequest{RunID: p.RunID, Write: true, ControlSessionID: "tab"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	p.CarryContext = true
	for _, lease := range []protocol.ACPLease{{}, {ControlSessionID: "tab", ControlGeneration: ack.ControlGeneration + 1}} {
		p.ACPLease = lease
		if _, perr := callJSON(t, e, e.member.ID, method, p); perr == nil || perr.Code != protocol.CodeConflict {
			t.Fatalf("switch with missing or stale lease %+v: %v", lease, perr)
		}
	}
	p.ACPLease = protocol.ACPLease{ControlSessionID: "tab", ControlGeneration: ack.ControlGeneration}
	if _, perr := callJSON(t, e, e.member.ID, method, p); perr != nil {
		t.Fatalf("switch by lease holder: %v", perr)
	}
	if got := e.runs.count(begun + "true"); got != 1 {
		t.Fatalf("switches carrying prior context = %d, want only the lease holder's", got)
	}
	refusal := fmt.Errorf("cannot start claude: %w", scheduler.ErrAdapterNotInstalled)
	e.runs.setErr(refusal)
	if _, perr := callJSON(t, e, e.member.ID, method, p); perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != refusal.Error() {
		t.Fatalf("switch lost the adapter refusal: %v", perr)
	}
}

func TestScopedSessionsDoNotOfferHarnessSwitch(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.ScopedSessions = true })
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodServerInfo, struct{}{})
	var info protocol.ServerInfoResult
	if perr != nil || json.Unmarshal(raw, &info) != nil {
		t.Fatalf("server.info: %s, %v", raw, perr)
	}
	if slices.Contains(info.Features, protocol.FeatureHarnessSwitch) {
		t.Fatal("scoped sessions advertised switching agents")
	}
}

func TestRunModeSwitchRefusalsAreTyped(t *testing.T) {
	for err, want := range map[error]string{
		fmt.Errorf("wrapped: %w", scheduler.ErrNotSwitchable): protocol.ErrorReasonNotSwitchable,
		scheduler.ErrSessionNotReported:                       protocol.ErrorReasonSessionNotReported,
		scheduler.ErrAdapterNotInstalled:                      protocol.ErrorReasonAdapterNotInstalled,
	} {
		perr := modeSwitchError(err)
		var data struct {
			Reason string `json:"reason"`
		}
		if perr == nil || perr.Code != protocol.CodeInvalidState || json.Unmarshal(perr.Data, &data) != nil || data.Reason != want {
			t.Fatalf("%v: %+v, want data.reason %s", err, perr, want)
		}
		if perr.Message != err.Error() {
			t.Fatalf("message %q, want the real error %q", perr.Message, err.Error())
		}
	}
	if perr := modeSwitchError(fmt.Errorf("%w: paused", scheduler.ErrInvalidTransition)); perr.Code != protocol.CodeInvalidState {
		t.Fatalf("invalid state: %+v", perr)
	}
}
