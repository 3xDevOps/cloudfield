package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/wake"
)

func TestPeerOffConversationAndWakeListeners(t *testing.T) {
	requests := []struct{ method, params string }{
		{"peer.shared", `{}`},
		{"peer.work", `{}`},
		{"peer.reply", `{"kind":"answer","receipts":["receipt-1"],"text":"Ready"}`},
		{protocol.MethodAssistantMemoryPeerPreview, `{"workspace_id":"ws-1","id":"entry-1","expected_version":1}`},
		{protocol.MethodAssistantMemoryPeerSuggestions, `{"workspace_id":"ws-1"}`},
		{protocol.MethodAssistantMemoryPeerResolveSuggestion, `{"workspace_id":"ws-1","id":"entry-1","expected_version":1,"action":"share"}`},
	}
	for _, listener := range []struct{ name, socket, separator string }{
		{"conversation", scheduler.AssistantToolSocket, "; allowed methods: "},
		{"wake", scheduler.AssistantOneOffSocket, "; offered: "},
	} {
		t.Run(listener.name, func(t *testing.T) {
			isWake := listener.socket == scheduler.AssistantOneOffSocket
			w := newIdleWorld(t)
			server, picks := &ruleServer{}, &pickLog{}
			w.caller = launchAgents{server}
			w.configure = func(c *Config) {
				c.Contexts, c.Levels = w.db, &contextlevel.Resolver{Trees: w.db, Logins: w.db}
				c.Access = true
				if isWake {
					c.Sandbox, c.Wake = true, true
				} else {
					c.Actions, c.Memory = true, true
					c.MemoryStore = StoreMemory{DB: w.db}
				}
				c.Picks, c.NoteWakeCall = picks, picks.note
			}
			w.start()
			if isWake {
				spec := wake.Spec{Batch: "wkb-1", Member: w.member, Prompt: acpmock.PromptWait, Methods: wake.Methods, Deadline: wake.Deadline}
				ref := contextlevel.Ref{Member: w.member, Kind: contextlevel.KindWake, Wake: spec.Batch}
				if err := w.db.Open(t.Context(), ref, contextlevel.Seen{Level: contextlevel.Team, Method: "start"}); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error, 1)
				go func() {
					_, err := (WakeRunner{S: w.svc}).RunOneOff(ctx, w.member, spec)
					done <- err
				}()
				defer func() {
					cancel()
					if err := wait(t, done); err != nil {
						t.Errorf("wake: %v", err)
					}
				}()
				w.untilOneOff()
			} else {
				w.until(w.prompt(acpmock.PromptWait, "k1").ID, protocol.AssistantQueueRunning)
			}

			socket := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), listener.socket)
			server.mu.Lock()
			start := len(server.calls)
			server.mu.Unlock()
			var wantCalls []string
			var wantTries []store.WakeTry
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			for _, req := range requests {
				err := coordtransport.ProtocolError(coordtransport.Call(ctx, socket, req.method, json.RawMessage(req.params), nil))
				var pe *protocol.Error
				if !errors.As(err, &pe) || pe.Code != protocol.CodeMethodNotFound {
					t.Fatalf("%s = %v, want method not found", req.method, err)
				}
				_, list, ok := strings.Cut(pe.Message, listener.separator)
				names := strings.Split(list, ", ")
				if !ok || slices.Contains(names, req.method) || !slices.Contains(names, protocol.MethodRunList) {
					t.Fatalf("%s: unexpected method list in %q", req.method, pe.Message)
				}

				if err := coordtransport.Call(ctx, socket, protocol.MethodRunList, struct{}{}, nil); err != nil {
					t.Fatalf("run.list after %s: %v", req.method, err)
				}
				wantCalls = append(wantCalls, protocol.MethodRunList)
				if isWake {
					wantTries = append(wantTries, store.WakeTry{Method: req.method, Outcome: store.WakeCallRefused, Reason: pe.Message},
						store.WakeTry{Method: protocol.MethodRunList, Outcome: store.WakeCallRead})
				}
			}

			server.mu.Lock()
			got := slices.Clone(server.calls[start:])
			server.mu.Unlock()
			if !slices.Equal(got, wantCalls) {
				t.Errorf("member calls = %v, want %v", got, wantCalls)
			}
			picks.mu.Lock()
			if len(picks.calls) != 0 || !slices.Equal(picks.tries, wantTries) {
				t.Errorf("picks = %d, wake calls = %+v, want no picks and %+v", len(picks.calls), picks.tries, wantTries)
			}
			picks.mu.Unlock()
			cards, err := w.db.AssistantCards(t.Context(), w.member)
			if err != nil || len(cards) != 0 {
				t.Errorf("cards = %d, %v, want none", len(cards), err)
			}
			queued, err := w.db.AssistantQueue(t.Context(), w.member, protocol.AssistantQueueQueued)
			if err != nil || len(queued) != 0 {
				t.Errorf("queued prompts = %d, %v, want none", len(queued), err)
			}
			confirms := w.svc.member(w.member).confirms
			confirms.mu.Lock()
			defer confirms.mu.Unlock()
			if len(confirms.waiting) != 0 {
				t.Errorf("%d calls waiting for approval", len(confirms.waiting))
			}
		})
	}
}
