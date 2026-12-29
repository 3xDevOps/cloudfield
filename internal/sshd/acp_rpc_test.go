package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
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
	// e.run runs in a terminal, as a Background session resumed as a
	// Standard one does, and the fake serves it the same log.
	if _, perr = callJSON(t, e, e.member.ID, protocol.MethodRunACPHistory, protocol.RunACPHistoryParams{RunID: string(e.run.ID)}); perr != nil {
		t.Fatalf("history of a terminal session that recorded a conversation over ACP before: %v", perr)
	}
	if _, perr = callJSON(t, e, e.member.ID, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: string(e.run.ID), Seq: 2}); perr != nil {
		t.Fatalf("an item of a terminal session that recorded a conversation over ACP before: %v", perr)
	}
	e.runs.acpStream = scheduler.ACPStream{}
	if _, perr = callJSON(t, e, e.member.ID, protocol.MethodRunACPHistory, protocol.RunACPHistoryParams{RunID: string(e.run.ID)}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("history of a terminal session that recorded nothing: %v", perr)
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

func (f *fakeRuns) DefaultAutoAllowActive(*domain.Run) bool { return false }

func (f *fakeRuns) ACPPending(run domain.RunID) []acphost.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acpPending[run]
}

func (f *fakeRuns) ACPPendingReplayed(_ context.Context, run domain.RunID) ([]acphost.Request, error) {
	f.mu.Lock()
	replayed := f.acpReplayed
	f.mu.Unlock()
	if replayed != nil {
		return replayed[run], nil
	}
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

func (f *fakeRuns) ACPSetOption(_ context.Context, run domain.RunID, optionID string, value any) error {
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

// A viewer's stream of a session with no agent attached ends when the agent
// starts, and takes its lease up again when it resubscribes.
func TestAnAnswerThatWakesItsSessionIsAdmittedOnceItsViewerIsBack(t *testing.T) {
	const same, fenced, nobody = "the same tab", "a lease taken away", "nobody"
	for _, c := range []struct {
		name string
		// awake is a session that was not asleep, gone is a lease whose
		// stream had ended before the answer, and fails is an answer the
		// session refuses with the stream still open.
		awake, gone, fails bool
		back               string
		answers            int
	}{
		{name: "the same tab is back", back: same, answers: 1},
		{name: "the lease is taken away", back: fenced},
		{name: "nobody is back", back: nobody},
		{name: "the session was awake", awake: true, back: same},
		{name: "the stream had ended before", gone: true, back: same},
		{name: "the session refuses the answer", fails: true, back: nobody, answers: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{ReconnectWindow: time.Second}) })
			run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
			if err := e.store.CreateRun(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			if !c.awake {
				e.runs.asleep = map[domain.RunID]time.Time{run.ID: time.Now()}
			}
			started := make(chan struct{})
			e.runs.acpStream = scheduler.ACPStream{Started: started}
			subscribe := func(generation uint64) (io.Closer, protocol.ACPStreamResponse, error) {
				return e.srv.Local(e.member.ID).ACP(t.Context(), protocol.ACPStreamRequest{
					RunID: string(run.ID), Write: true, ControlSessionID: "tab-1", ControlGeneration: generation,
				})
			}
			_, ack, err := subscribe(0)
			if err != nil || !ack.HasControl || ack.Live {
				t.Fatalf("the first stream: %+v, %v", ack, err)
			}
			end := func() {
				e.runs.mu.Lock()
				e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
				e.runs.mu.Unlock()
				close(started)
				for lease, _ := e.srv.cfg.Control.Status(string(run.ID)); lease.Connected; lease, _ = e.srv.cfg.Control.Status(string(run.ID)) {
					time.Sleep(time.Millisecond)
				}
			}
			if c.gone {
				end()
			}
			settled := make(chan struct{})
			e.runs.onSettle = func() {
				switch {
				case c.fails:
					e.runs.mu.Lock()
					e.runs.err = control.ErrStale
					e.runs.mu.Unlock()
				case !c.gone:
					end()
				}
				close(settled)
			}
			result := make(chan *protocol.Error, 1)
			go func() {
				_, perr := callJSON(t, e, e.member.ID, protocol.MethodRunInputAnswer, protocol.RunInputAnswerParams{
					RunID: string(run.ID), RequestID: "r1", OptionID: "allow",
					ACPLease: protocol.ACPLease{ControlSessionID: "tab-1", ControlGeneration: ack.ControlGeneration},
				})
				result <- perr
			}()
			<-settled
			time.Sleep(50 * time.Millisecond)
			switch c.back {
			case same:
				stream, again, subErr := subscribe(ack.ControlGeneration)
				if subErr != nil || !again.HasControl || again.ControlGeneration != ack.ControlGeneration {
					t.Fatalf("the stream again: %+v, %v", again, subErr)
				}
				defer func() { _ = stream.Close() }()
			case fenced:
				e.srv.cfg.Control.Fence(string(run.ID))
			}
			perr := <-result
			answers := 0
			e.runs.mu.Lock()
			for _, call := range e.runs.calls {
				if strings.HasPrefix(call, "acp.answer:") {
					answers++
				}
			}
			e.runs.mu.Unlock()
			if answers != c.answers {
				t.Fatalf("answer: %v, %d handed on, want %d", perr, answers, c.answers)
			}
			if refused := perr != nil && perr.Code == protocol.CodeConflict; refused == (c.answers == 1 && !c.fails) {
				t.Fatalf("answer: %v", perr)
			}
		})
	}
}
