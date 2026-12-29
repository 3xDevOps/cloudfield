package sshd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/approvals"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// presenceEnv builds a test env whose presence seam is the real service,
// consuming the env's bus exactly as the server wires it.
func presenceEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnv(t, func(c *Config) {
		svc, err := approvals.New(approvals.Config{Bus: c.Bus})
		if err != nil {
			t.Fatalf("approvals.New: %v", err)
		}
		if err := svc.Start(context.Background()); err != nil {
			t.Fatalf("approvals.Start: %v", err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		c.Services.Approvals = svc
	})
}

// eventually polls fn until it reports success or the deadline passes. The
// deadline is generous because CI runners are small and run every package
// in parallel: a background loop on a short ticker can be starved for far
// longer than its period, and the cost of a slow pass is a few seconds
// while the cost of a tight bound is a flake that fails the whole run.
func eventually(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Bob's watcher indicator shows up on Ada's run while he is attached to it.
func TestWatcherIndicatorAcrossClients(t *testing.T) {
	t.Parallel()
	e := presenceEnv(t)
	bobSigner, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	bobControl := controlAs(t, e, bobSigner)

	// Bob watches Ada's run: attaching is what makes him a watcher, and
	// the run's watcher list is what a run card renders.
	if ack := attachAs(t, e, bobSigner, e.run.ID, false); !ack.OK {
		t.Fatalf("Bob's attach = %+v, want ok", ack)
	}
	var ttl protocol.PresenceHeartbeatResult
	if err := bobControl.Call(protocol.MethodPresenceHeartbeat, protocol.PresenceHeartbeatParams{
		WorkspaceID: string(e.ws.ID),
	}, &ttl); err != nil {
		t.Fatalf("presence.heartbeat: %v", err)
	}
	if ttl.TTLSeconds <= 0 {
		t.Fatalf("heartbeat ttl = %d, want a positive TTL", ttl.TTLSeconds)
	}

	ada := controlClient(t, e)
	var watchers protocol.PresenceRosterResult
	eventually(t, "Bob's watcher indicator on Ada's run", func() bool {
		watchers = protocol.PresenceRosterResult{}
		if err := ada.Call(protocol.MethodPresenceRoster, protocol.PresenceRosterParams{
			WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID),
		}, &watchers); err != nil {
			t.Fatalf("presence.roster: %v", err)
		}
		return len(watchers.Members) == 1
	})
	w := watchers.Members[0]
	if w.MemberID != string(bob.ID) || w.State != string(events.PresenceWatching) ||
		len(w.Watching) != 1 || w.Watching[0] != string(e.run.ID) {
		t.Fatalf("watcher = %+v, want Bob watching %s", w, e.run.ID)
	}
}

// Without the service wired the methods degrade to CodeUnavailable
// instead of failing the connection.
func TestPresenceMethodsUnavailableWithoutService(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	c := controlClient(t, e)
	for _, call := range []struct {
		method string
		params any
	}{
		{protocol.MethodPresenceHeartbeat, protocol.PresenceHeartbeatParams{WorkspaceID: string(e.ws.ID)}},
		{protocol.MethodPresenceRoster, protocol.PresenceRosterParams{}},
	} {
		err := c.Call(call.method, call.params, nil)
		var pe *protocol.Error
		if !errors.As(err, &pe) || pe.Code != protocol.CodeUnavailable {
			t.Fatalf("%s = %v, want CodeUnavailable", call.method, err)
		}
	}
}

// A member typing in a run's composer reaches the run's watchers as a live
// event attributed to them; a viewer cannot type into the run.
func TestPresenceTypingPublishesEphemeralEvent(t *testing.T) {
	t.Parallel()
	e := presenceEnv(t)
	ctx := context.Background()
	bobSigner, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	viewerSigner, _ := addMember(t, e, "Vera", domain.RoleViewer, false)

	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeTyping}},
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Close() }()

	params := protocol.PresenceTypingParams{RunID: string(e.run.ID), SourceID: "first-tab", Text: strings.Repeat("é", protocol.CollaborationMaxBodyBytes/2)}
	wantDenied(t, controlAs(t, e, viewerSigner).Call(protocol.MethodPresenceTyping, params, nil), "viewer presence.typing")
	bobControl := controlAs(t, e, bobSigner)
	var info protocol.ServerInfoResult
	if err := bobControl.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil || !slices.Contains(info.Features, protocol.FeatureDraftPreviews) {
		t.Fatalf("server.info features = %v, %v; want draft previews", info.Features, err)
	}
	tooLong := params
	tooLong.Text += "x"
	if err := wireErrOf(t, bobControl.Call(protocol.MethodPresenceTyping, tooLong, nil)); err.Code != protocol.CodeInvalidParams {
		t.Fatalf("oversized draft: %v", err)
	}
	send := func(want events.TypingPayload) {
		t.Helper()
		if err := bobControl.Call(protocol.MethodPresenceTyping, params, nil); err != nil {
			t.Fatalf("presence.typing: %v", err)
		}
		select {
		case ev := <-sub.Events():
			if ev.ActorID != bob.ID || ev.RunID != e.run.ID || ev.Seq != 0 || ev.Payload != want {
				t.Fatalf("unexpected typing event: actor %s session %s seq %d, payload matches = %v", ev.ActorID, ev.RunID, ev.Seq, ev.Payload == want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for the typing event")
		}
	}
	send(events.TypingPayload{SourceID: params.SourceID, Text: params.Text})
	params.Idle = true
	send(events.TypingPayload{SourceID: params.SourceID, Text: params.Text, Idle: true})
	params.Stopped = true
	send(events.TypingPayload{SourceID: params.SourceID, Stopped: true})
	params = protocol.PresenceTypingParams{RunID: string(e.run.ID)}
	send(events.TypingPayload{})
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if !slices.Equal(e.runs.typed, []domain.RunID{e.run.ID, e.run.ID}) {
		t.Fatalf("typing activity = %v, want only the two active edits", e.runs.typed)
	}
}

func TestTypingStreamRequiresLiveWatchAndEveryWorkspace(t *testing.T) {
	t.Parallel()
	w := newScopeWorld(t)
	s := w.e.srv
	stream, err := s.Local(w.a.ID).Events(t.Context(), protocol.SubscribeRequest{
		Types: []string{string(events.TypeTyping), string(events.TypeServerUpdate)},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	r := bufio.NewReader(stream)
	watch := func(run *domain.Run, state events.PresenceState) {
		t.Helper()
		s.publishPresence(run, w.a.ID, state)
		eventually(t, "A's watch transition", func() bool {
			return s.cfg.Services.Approvals.Watching(w.a.ID, run.WorkspaceID, run.ID) == (state == events.PresenceWatching)
		})
	}
	check := func(run *domain.Run, want bool) {
		t.Helper()
		params := protocol.PresenceTypingParams{RunID: string(run.ID), Text: "  unsent\n", Idle: true}
		if err := w.call(t, "S", protocol.MethodPresenceTyping, params, nil); err != nil {
			t.Fatal(err)
		}
		w.endStream(t)
		var ev protocol.Event
		readJSONLine(t, r, &ev)
		if want {
			var draft events.TypingPayload
			if ev.Type != string(events.TypeTyping) || ev.RunID != params.RunID || json.Unmarshal(ev.Payload, &draft) != nil || draft.Text != params.Text || !draft.Idle {
				t.Fatalf("expected idle draft for %s, got %+v", run.ID, ev)
			}
			readJSONLine(t, r, &ev)
		}
		if ev.Type != string(events.TypeServerUpdate) {
			t.Fatalf("unexpected event before stream marker: %+v", ev)
		}
	}
	// A owns the primary workspace, but not runA's extra repository.
	watch(w.runA, events.PresenceWatching)
	check(w.runA, false)
	check(w.runUA, false)
	watch(w.runUA, events.PresenceWatching)
	check(w.runUA, true)
	watch(w.runUA, events.PresenceOnline)
	check(w.runUA, false)
}
