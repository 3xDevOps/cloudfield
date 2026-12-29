package tools

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// rememberChecker answers assistant.remember_check with the params it got.
type rememberChecker struct{ *fakeCaller }

func (c rememberChecker) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	got, rpcErr := c.fakeCaller.Call(ctx, method, params)
	if method == protocol.MethodAssistantRememberCheck {
		return params, nil
	}
	return got, rpcErr
}

// A socket that offers some methods answers no other, even one it serves
// itself, and an offered method that shows a card still reads what its card
// needs from the server.
func TestDispatchAnswersOnlyOfferedMethods(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCaller{}
	var cards []string
	srv := &Server{Caller: rememberChecker{fc}, Member: "m1", Offered: []string{protocol.MethodAssistantRemember},
		Marked: func(context.Context) bool { return true },
		Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
			cards = append(cards, c.Method)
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

	for _, method := range []string{protocol.MethodAssistantDocs, protocol.MethodAssistantViewContext, protocol.MethodRunGet} {
		if code := rpcCode(t, coordtransport.Call(t.Context(), sock, method, map[string]any{"run_id": "run-1"}, nil)); code != protocol.CodeMethodNotFound {
			t.Fatalf("%s not offered: code %d, want %d", method, code, protocol.CodeMethodNotFound)
		}
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("an unoffered method reached the server: %v", got)
	}
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodAssistantRemember, map[string]any{"text": "Prefer small PRs"}, nil); err != nil {
		t.Fatalf("offered assistant.remember: %v", err)
	}
	if !slices.Contains(fc.called(), protocol.MethodAssistantRememberCheck) || !slices.Equal(cards, []string{protocol.MethodAssistantRemember}) {
		t.Fatalf("offered assistant.remember: server calls %v, cards %v; want its check and its card", fc.called(), cards)
	}
}
