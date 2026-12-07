package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

func callJSON(t *testing.T, e *testEnv, member domain.MemberID, method string, params any) (json.RawMessage, *protocol.Error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return e.srv.Local(member).Call(t.Context(), method, raw)
}

func TestACPInputNeedsTheControlLease(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	answer := func(member domain.MemberID, lease protocol.ACPLease) *protocol.Error {
		_, perr := callJSON(t, e, member, protocol.MethodRunInputAnswer, protocol.RunInputAnswerParams{
			RunID: string(run.ID), RequestID: "r1", OptionID: "allow", Values: map[string]any{"db": "postgres"}, ACPLease: lease,
		})
		return perr
	}
	if perr := answer(e.member.ID, protocol.ACPLease{}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("answer without a lease: %v", perr)
	}

	writer, ack, err := e.srv.Local(e.member.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "tab-1"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	lease := protocol.ACPLease{ControlSessionID: "tab-1", ControlGeneration: ack.ControlGeneration}
	if perr := answer(e.member.ID, protocol.ACPLease{ControlSessionID: "tab-2", ControlGeneration: ack.ControlGeneration}); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("answer from a session without the lease: %v", perr)
	}
	_, viewer := addMember(t, e, "Vic", domain.RoleViewer, false)
	if perr := answer(viewer.ID, lease); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("answer from a viewer: %v", perr)
	}
	if perr := answer(e.member.ID, lease); perr != nil {
		t.Fatalf("answer from the lease holder: %v", perr)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunACPCancel, protocol.RunACPCancelParams{RunID: string(run.ID), ACPLease: lease}); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunACPSetOption, map[string]any{
		"run_id": run.ID, "option_id": "mode", "value": 3, "control_session_id": "tab-1", "control_generation": ack.ControlGeneration,
	}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("set_option with a number: %v", perr)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunACPSetOption, protocol.RunACPSetOptionParams{
		RunID: string(run.ID), OptionID: "mode", Value: json.RawMessage(`"plan"`), ACPLease: lease,
	}); perr != nil {
		t.Fatal(perr)
	}
	want := []string{
		fmt.Sprintf("acp.answer:%s:r1:allow:map[db:postgres]", run.ID),
		fmt.Sprintf("acp.cancel:%s", run.ID),
		fmt.Sprintf("acp.set_option:%s:mode:plan", run.ID),
	}
	e.runs.mu.Lock()
	calls := slices.Clone(e.runs.calls)
	e.runs.mu.Unlock()
	for _, w := range want {
		if !slices.Contains(calls, w) {
			t.Fatalf("calls %v, want %s", calls, w)
		}
	}
}

func TestACPHistoryAndItem(t *testing.T) {
	e, run := newACPEnv(t)
	big := acphost.Item{Seq: 2, Kind: acphost.KindToolCall, ToolCall: &acphost.ToolCall{ID: "t1", Output: strings.Repeat("x", 64<<10)}}
	e.runs.acpStream = scheduler.ACPStream{Replay: []acphost.Item{{Seq: 1, Kind: acphost.KindTurnStart}, big}}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodRunACPHistory, protocol.RunACPHistoryParams{RunID: string(run.ID)})
	if perr != nil {
		t.Fatal(perr)
	}
	var page protocol.RunACPHistoryResult
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Frames) != 2 || page.Frames[1].Seq != 2 || !page.Frames[1].Truncated {
		t.Fatalf("history %+v", page)
	}
	raw, perr = callJSON(t, e, e.member.ID, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: string(run.ID), Seq: 2})
	if perr != nil {
		t.Fatal(perr)
	}
	var item protocol.RunACPItemResult
	if err := json.Unmarshal(raw, &item); err != nil || !strings.Contains(string(item.Item), strings.Repeat("x", 64<<10)) {
		t.Fatalf("full item missing its output (%v)", err)
	}
	if _, perr = callJSON(t, e, e.member.ID, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: string(run.ID), Seq: 9}); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("missing item: %v", perr)
	}
	if _, perr = callJSON(t, e, e.member.ID, protocol.MethodRunACPHistory, protocol.RunACPHistoryParams{RunID: string(e.run.ID)}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("history of a terminal session: %v", perr)
	}
}

func TestACPAlreadyAnsweredIsTyped(t *testing.T) {
	perr := acpError(fmt.Errorf("wrapped: %w", acphost.ErrAlreadyAnswered))
	var data struct {
		Reason string `json:"reason"`
	}
	if perr == nil || perr.Code != protocol.CodeConflict || json.Unmarshal(perr.Data, &data) != nil || data.Reason != protocol.ErrorReasonAlreadyAnswered {
		t.Fatalf("already answered: %+v", perr)
	}
	if perr := acpError(scheduler.ErrACPNotRunning); perr.Code != protocol.CodeUnavailable {
		t.Fatalf("not running: %+v", perr)
	}
	if perr := acpError(errors.Join(scheduler.ErrACPItemNotFound)); perr.Code != protocol.CodeNotFound {
		t.Fatalf("missing item: %+v", perr)
	}
}

func TestACPExpiredItemRevalidatesPermissionBeforeHistory(t *testing.T) {
	e, run := newACPEnv(t)
	_, viewer := addMember(t, e, "Retained history viewer", domain.RoleViewer, false)
	e.runs.setErr(fmt.Errorf("private /host/log: %w", acphost.ErrHistoryExpired))
	params := protocol.RunACPItemParams{RunID: string(run.ID), Seq: 7}
	_, perr := callJSON(t, e, viewer.ID, protocol.MethodRunACPItem, params)
	if perr == nil || perr.Code != protocol.CodeUnavailable || perr.Message != "earlier agent conversation history has expired" {
		t.Fatalf("expired item = %+v", perr)
	}
	e.runs.mu.Lock()
	calls := len(e.runs.calls)
	e.runs.mu.Unlock()
	if err := e.store.DeleteMember(context.Background(), viewer.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, perr = callJSON(t, e, viewer.ID, protocol.MethodRunACPItem, params)
	if perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("revoked expiry probe = %+v", perr)
	}
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if len(e.runs.calls) != calls {
		t.Fatal("revoked viewer reached retained ACP history")
	}
}

func (f *fakeRuns) ACPSubscribe(run domain.RunID, afterSeq int64) (scheduler.ACPStream, error) {
	if err := f.record(fmt.Sprintf("acp.subscribe:%s:%d", run, afterSeq)); err != nil {
		return scheduler.ACPStream{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	stream := f.acpStream
	if stream.Cancel == nil {
		stream.Cancel = func() {}
	}
	return stream, nil
}

func (f *fakeRuns) ACPPending(run domain.RunID) []acphost.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acpPending[run]
}

func (f *fakeRuns) ACPPendingReplayed(_ context.Context, run domain.RunID) ([]acphost.Request, error) {
	return f.ACPPending(run), nil
}

func (f *fakeRuns) ACPAnswer(run domain.RunID, requestID, optionID string, values map[string]any) error {
	return f.record(fmt.Sprintf("acp.answer:%s:%s:%s:%v", run, requestID, optionID, values))
}

func (f *fakeRuns) ACPCancel(_ context.Context, run domain.RunID) error {
	return f.record(fmt.Sprintf("acp.cancel:%s", run))
}

func (f *fakeRuns) Interrupt(_ context.Context, run *domain.Run, actor domain.MemberID) (func() error, error) {
	if err := f.record(fmt.Sprintf("interrupt:%s:%s", run.ID, actor)); err != nil {
		return nil, err
	}
	if f.interruptAnswer != nil {
		return f.interruptAnswer, nil
	}
	return func() error { return nil }, nil
}

func (f *fakeRuns) ACPSetOption(ctx context.Context, run domain.RunID, optionID string, value any, admit func() error) error {
	if err := admit(); err != nil {
		return err
	}
	if f.optionPending != nil {
		if err := f.optionPending(ctx); err != nil {
			return err
		}
	}
	return f.record(fmt.Sprintf("acp.set_option:%s:%s:%v", run, optionID, value))
}

func (f *fakeRuns) ACPSetModelEffort(_ context.Context, run *domain.Run, actor domain.MemberID, model, effort string) (string, string, error) {
	return strings.ToLower(model), strings.ToLower(effort), f.record(fmt.Sprintf("acp.set_model_effort:%s:%s:%s:%s", run.ID, actor, model, effort))
}

func (f *fakeRuns) ACPHistory(run domain.RunID, beforeSeq int64, limit int) (acphost.HistoryPage, error) {
	if err := f.record(fmt.Sprintf("acp.history:%s:%d:%d", run, beforeSeq, limit)); err != nil {
		return acphost.HistoryPage{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return acphost.HistoryPage{Items: f.acpStream.Replay, OldestSeq: f.acpStream.OldestSeq, TruncatedBefore: f.acpStream.TruncatedBefore}, nil
}

func (f *fakeRuns) ACPItem(run domain.RunID, seq int64) (acphost.Item, error) {
	if err := f.record(fmt.Sprintf("acp.item:%s:%d", run, seq)); err != nil {
		return acphost.Item{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, it := range f.acpStream.Replay {
		if it.Seq == seq {
			return it, nil
		}
	}
	return acphost.Item{}, scheduler.ErrACPItemNotFound
}

func TestACPOptionWaitAllowsInputOnTheSameLease(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	writer, ack, err := e.srv.Local(e.member.ID).ACP(ctx, protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "tab-option"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	lease := protocol.ACPLease{ControlSessionID: "tab-option", ControlGeneration: ack.ControlGeneration}
	pending, answered := make(chan struct{}), make(chan struct{})
	e.runs.optionPending = func(ctx context.Context) error {
		close(pending)
		select {
		case <-answered:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	call := func(method string, params any) *protocol.Error {
		raw, err := json.Marshal(params)
		if err != nil {
			panic(err)
		}
		_, perr := e.srv.Local(e.member.ID).Call(ctx, method, raw)
		return perr
	}
	done := make(chan *protocol.Error, 1)
	go func() {
		done <- call(protocol.MethodRunACPSetOption, protocol.RunACPSetOptionParams{
			RunID: string(run.ID), OptionID: "mode", Value: json.RawMessage(`"plan"`), ACPLease: lease,
		})
	}()
	select {
	case <-pending:
	case err := <-done:
		t.Fatalf("option returned before the agent answered: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if perr := call(protocol.MethodRunInputAnswer, protocol.RunInputAnswerParams{
		RunID: string(run.ID), RequestID: "permission", OptionID: "allow", ACPLease: lease,
	}); perr != nil {
		t.Fatalf("answer while setting the option: %v", perr)
	}
	close(answered)
	if perr := <-done; perr != nil {
		t.Fatalf("set option: %v", perr)
	}
}
