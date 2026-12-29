package scheduler

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// agentStore is what an agent's CLI holds: the conversation it is asked about
// and the copy it makes of that, which keeps extra messages too many.
type agentStore struct {
	sent  []string
	extra int
	// opens is the conversation omp opens in place of one the agent holds.
	opens string
	empty bool
}

const (
	copiedConversation = "0190b7a0-0000-7000-8000-000000000001"
	strayConversation  = "0190b7a0-0000-7000-8000-000000000002"
)

func (a agentStore) list(from string) []map[string]any {
	list := []map[string]any{}
	for i, text := range a.sent {
		if from != "" && strconv.Itoa(i-a.extra) == from {
			break
		}
		list = append(list, map[string]any{"id": strconv.Itoa(i), "entryId": strconv.Itoa(i), "text": text,
			"type": "user.message", "data": map[string]any{"content": text}})
	}
	return list
}

func (a agentStore) serveScript(in io.Reader, out, _ io.Writer) {
	enc := json.NewEncoder(out)
	_ = enc.Encode(map[string]any{"messages": a.list("")})
	lines := bufio.NewScanner(in)
	if lines.Scan() {
		_ = enc.Encode(map[string]any{"id": copiedConversation, "messages": a.list(lines.Text()), "cost": 1.5, "empty": a.empty})
	}
}

func (a agentStore) serveRPC(in io.Reader, out, _ io.Writer) {
	id, from := a.opens, ""
	enc, lines := json.NewEncoder(out), bufio.NewScanner(in)
	if a.opens == strayConversation {
		_ = enc.Encode(map[string]any{"type": "ready"})
	}
	for lines.Scan() {
		var req struct{ ID, Type, EntryID string }
		_ = json.Unmarshal(lines.Bytes(), &req)
		var data any
		switch req.Type {
		case "get_state":
			data = map[string]any{"sessionId": id, "sessionFile": "/copy.jsonl"}
		case "get_branch_messages", "get_fork_messages":
			data = map[string]any{"messages": a.list(from)}
		case "branch", "fork":
			id, from = copiedConversation, req.EntryID
			data = map[string]any{"cancelled": false}
		}
		_ = enc.Encode(map[string]any{"type": "session_info_changed"})
		_ = enc.Encode(map[string]any{"type": "response", "id": req.ID, "command": req.Type, "success": true, "data": data})
	}
}

// serveCopilot answers one event at a time, as pages.
func (a agentStore) serveCopilot(in io.Reader, out, _ io.Writer) {
	from := ""
	for r := bufio.NewReader(in); ; {
		header, err := textproto.NewReader(r).ReadMIMEHeader()
		if err != nil {
			return
		}
		n, _ := strconv.Atoi(header.Get("Content-Length"))
		body := make([]byte, n)
		if _, err = io.ReadFull(r, body); err != nil {
			return
		}
		var req struct {
			ID     int
			Method string
			Params struct{ SessionID, ToEventID, Cursor string }
		}
		_ = json.Unmarshal(body, &req)
		result := map[string]any{}
		switch req.Method {
		case "sessions.readPersistedEvents":
			events := append([]map[string]any{{"type": "user.message", "agentId": "helper", "data": map[string]any{"content": "again"}}}, a.list(map[bool]string{true: from}[req.Params.SessionID == copiedConversation])...)
			at, _ := strconv.Atoi(req.Params.Cursor)
			result = map[string]any{"events": events[min(at, len(events)):min(at+1, len(events))], "cursor": strconv.Itoa(at + 1), "hasMore": at+1 < len(events)}
		case "sessions.fork":
			from = req.Params.ToEventID
			result["sessionId"] = copiedConversation
		}
		for _, frame := range []any{map[string]any{"jsonrpc": "2.0", "method": "session.event"}, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}} {
			body, _ = json.Marshal(frame)
			_, _ = fmt.Fprintf(out, "Content-Length: %d\r\n\r\n%s", len(body), body)
		}
	}
}

func copyEnv(t *testing.T, agent string, messages ...string) (*testEnv, *sideRuntime, domain.RunID) {
	t.Helper()
	side := &sideRuntime{}
	e, _ := newACPEnv(t, func(cfg *Config) {
		side.acpRuntime = cfg.Runtime.(*acpRuntime)
		cfg.Runtime = side
	})
	installInHome(t, e, "pi-acp")
	return e, side, e.converse(t, agent, messages...)
}

// An agent whose ACP server copies no part of a conversation goes on in the
// copy its CLI makes, at the cost the agent counts on from there, and the undo
// puts the original back.
func TestUnwindCopiesWithTheAgentsCLI(t *testing.T) {
	t.Parallel()
	store := agentStore{sent: []string{"say pong\n\nYour instructions", "again", "third", "again"}}
	for agent, tc := range map[string]struct {
		serve func(agentStore, io.Reader, io.Writer, io.Writer)
		cost  float64
	}{
		"omp": {agentStore.serveRPC, 4}, "pi": {agentStore.serveRPC, 0}, "copilot": {agentStore.serveCopilot, 0},
		"gemini": {agentStore.serveScript, 1.5}, "opencode": {agentStore.serveScript, 1.5},
	} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			e, side, run := copyEnv(t, agent, "say pong", "again", "third", "again")
			original := e.sched.acp.session(run).SessionID()
			store := store
			store.opens = original
			home, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			// Of what omp opens instead, a copy it makes goes, and a
			// conversation somebody had already stays.
			made, older := ".omp/agent/sessions/w/2_"+strayConversation+".jsonl", ".omp/agent/sessions/w/1_"+strayConversation+".jsonl"
			writeHomeFile(t, home, older, "{}")
			time.Sleep(20 * time.Millisecond)
			if agent == "omp" {
				store.opens = strayConversation
			}
			side.mu.Lock()
			side.serve = func(in io.Reader, out, stderr io.Writer) {
				if agent == "omp" {
					// A file's birth time runs a tick behind the clock.
					time.Sleep(20 * time.Millisecond)
					writeHomeFile(t, home, made, "{}")
				}
				tc.serve(store, in, out, stderr)
			}
			side.mu.Unlock()
			if err = e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("again")), false, false, admitNow); err != nil {
				t.Fatal(err)
			}
			if got := e.sched.acp.session(run).SessionID(); got != copiedConversation {
				t.Fatalf("the session is on %q, want the copy", got)
			}
			if cost, _, costErr := e.db.RunAgentCost(t.Context(), run); costErr != nil || cost != tc.cost {
				t.Fatalf("the copy counts on from %v, %v, want %v", cost, costErr, tc.cost)
			}
			if _, err = os.Stat(filepath.Join(home, made)); !os.IsNotExist(err) {
				t.Fatalf("the copy omp left: %v", err)
			}
			if _, err = os.Stat(filepath.Join(home, older)); err != nil {
				t.Fatalf("a conversation from before the copy: %v", err)
			}
			page, err := e.sched.ACPHistory(run, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			unwind := page.Items[slices.IndexFunc(page.Items, isUnwind)].Unwind
			if unwind.Messages != 1 || unwind.Previous != original {
				t.Fatalf("unwound %+v, want the last message", unwind)
			}
			side.mu.Lock()
			spec, exec := side.specs[0], side.execs[0]
			side.mu.Unlock()
			if spec.WorkingDir != "/workspace" || !exec.exited() {
				t.Fatalf("the copier ran in %q and exited %v", spec.WorkingDir, exec.exited())
			}
			if err = e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, isUnwind), true, false, admitNow); err != nil {
				t.Fatal(err)
			}
			if got := e.sched.acp.session(run).SessionID(); got != original {
				t.Fatalf("after the undo the session is on %q, want %s", got, original)
			}
		})
	}
}

// The first message needs no copy, and one that cannot be found for certain,
// or a copy that ends elsewhere, leaves the agent as it is.
func TestUnwindCopyOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, at string
		store    agentStore
		exits    bool
		err      string
		refused  bool
	}{
		{name: "the first message", at: "say pong", store: agentStore{sent: []string{"say pong", "second"}}},
		{name: "a message with nothing left before it", at: "second", store: agentStore{sent: []string{"say pong", "second"}, empty: true}},
		{name: "a message the agent does not list", at: "second", store: agentStore{sent: []string{"say pong"}}, err: "holds this message 0 times", refused: true},
		{name: "a copy that keeps the message", at: "second", store: agentStore{sent: []string{"say pong", "second"}, extra: 1}, err: "does not end at the message"},
		{name: "a CLI that exits", at: "second", exits: true, err: "exited before it copied the conversation: no such conversation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, side, run := copyEnv(t, "gemini", "say pong", "second")
			side.mu.Lock()
			side.serve = tc.store.serveScript
			if tc.exits {
				side.serve = func(_ io.Reader, _, stderr io.Writer) { _, _ = io.WriteString(stderr, "no such conversation\n") }
			}
			side.mu.Unlock()
			agent := lastExec(side.acpRuntime)
			err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted(tc.at)), false, false, admitNow)
			if tc.err == "" {
				if err != nil || !agent.exited() {
					t.Fatalf("unwind to the first message = %v, old agent exited %v", err, agent.exited())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) || errors.Is(err, acphost.ErrUnwind) != tc.refused {
				t.Fatalf("unwind = %v, want %q", err, tc.err)
			}
			if agent.exited() || e.sched.Switching(run) != "" {
				t.Fatal("a failed copy replaced the agent or left the session switching")
			}
		})
	}
}

// The sandbox can replace the CLI with one that never stops answering.
func TestUnwindCopyBoundsWhatItReads(t *testing.T) {
	t.Parallel()
	e, side, run := copyEnv(t, "copilot", "say pong", "second")
	side.mu.Lock()
	side.serve = func(in io.Reader, out, _ io.Writer) {
		go func() { _, _ = io.Copy(io.Discard, in) }()
		header := []byte("Pad: " + strings.Repeat("a", 4000) + "\n")
		for {
			if _, err := out.Write(header); err != nil {
				return
			}
		}
	}
	side.mu.Unlock()
	err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, false, admitNow)
	if err == nil || !strings.Contains(err.Error(), "sent more than 128 MiB") {
		t.Fatalf("unwind = %v, want the limit", err)
	}
}
