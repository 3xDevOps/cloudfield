package tools

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// askingCaller lists question q-1 of run-1 in Needs you.
type askingCaller struct{ *fakeCaller }

func (c askingCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAttentionList {
		return json.RawMessage(`{"items":[{"kind":"ask","run_id":"run-1","question":{"id":"q-1","state":"open","answers":true,"version":1,"text":"Merge?","options":[{"id":"a","label":"Yes"}]}}]}`), nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

// An answer in a turn the Assistant started on its own goes to its door
// with assistant-actions on too: no replay of a recorded answer passes it.
func TestAWakesAnswerGoesToItsDoorWithActionsOn(t *testing.T) {
	caller := askingCaller{&fakeCaller{}}
	confirms := 0
	srv := &Server{Caller: caller, Member: "m2", Wake: true, Actions: true,
		Offered:   []string{protocol.MethodQuestionAnswer},
		Delegates: func(context.Context) (bool, error) { return false, nil },
		Confirm: func(ctx context.Context, c protocol.AssistantConfirmation) error {
			Decided(ctx)
			confirms++
			return &protocol.Error{Code: protocol.CodeDenied, Message: "recorded"}
		},
		Note: func(context.Context, string, *protocol.Error) *protocol.Error { return nil }}
	_, perr := srv.dispatch(t.Context(), protocol.Request{Method: protocol.MethodQuestionAnswer,
		Params: json.RawMessage(`{"question_id":"q-1","option_id":"a","run_id":"run-1"}`)})
	if perr == nil || perr.Message != "recorded" || confirms != 1 || slices.Contains(caller.called(), protocol.MethodQuestionAnswer) {
		t.Fatalf("answer of a wake = %v, confirms %d, called %v; want it decided at its door and never sent", perr, confirms, caller.called())
	}
}

type noted struct {
	method  string
	refused string
}

// A wake's socket counts each call once: a read as a read, a call refused
// before its card with the refusal, and none that Confirm decided. A
// question.answer there needs no grant: its door decides it.
func TestWakeSocketCountsEachCallOnce(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var notes []noted
	confirms := 0
	srv := &Server{Caller: askingCaller{&fakeCaller{}}, Member: "m1", Wake: true,
		Offered:   []string{protocol.MethodRunList, protocol.MethodQuestionAnswer},
		Delegates: func(context.Context) (bool, error) { return false, nil },
		Confirm: func(ctx context.Context, c protocol.AssistantConfirmation) error {
			Decided(ctx)
			confirms++
			return &protocol.Error{Code: protocol.CodeDenied, Message: "recorded"}
		},
		Note: func(_ context.Context, method string, refused *protocol.Error) *protocol.Error {
			mu.Lock()
			defer mu.Unlock()
			n := noted{method: method}
			if refused != nil {
				n.refused = refused.Message
			}
			notes = append(notes, n)
			return nil
		}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})

	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunList, map[string]any{}, nil); err != nil {
		t.Fatalf("run.list: %v", err)
	}
	_ = coordtransport.Call(t.Context(), sock, protocol.MethodRunGet, map[string]any{"run_id": "run-1"}, nil)
	_ = coordtransport.Call(t.Context(), sock, protocol.MethodQuestionAnswer, map[string]any{"question_id": "q-1", "option_id": "a"}, nil)

	mu.Lock()
	defer mu.Unlock()
	want := []noted{{method: protocol.MethodRunList},
		{method: protocol.MethodRunGet, refused: "method not offered in this session: run.get; offered: run.list, question.answer"}}
	if confirms != 1 || len(notes) != len(want) || notes[0] != want[0] || notes[1] != want[1] {
		t.Fatalf("confirms %d, counted %+v; want the answer confirmed and %+v", confirms, notes, want)
	}
}
