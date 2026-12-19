// Package codexmock is a fake Codex app-server for tests: it answers the
// JSON-RPC lines codexapp's client sends through the bridge, and lets a test
// play the terminal's side by starting threads and changing their status.
package codexmock

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
)

type thread struct {
	id        string
	ephemeral bool
	parent    string
	updatedAt int64
	status    map[string]any
	turns     []turn
	// fields are further thread fields a test sets, such as agentRole.
	fields map[string]any
}

type turn struct {
	id       string
	status   string
	messages []string
}

type Request struct {
	Method string
	Params json.RawMessage
}

type Server struct {
	mu       sync.Mutex
	out      io.Writer
	threads  map[string]*thread
	order    []string
	requests []Request
	// lateInterrupt ends a turn before its turn/interrupt arrives.
	lateInterrupt bool
	// failSteer makes turn/steer fail as it does when the turn ends first.
	failSteer bool
	// silentSteer applies a turn/steer and never answers it.
	silentSteer bool
	// failStart refuses every turn/start as one for an unloaded thread.
	failStart bool
	// silentList leaves every thread/loaded/list unanswered, as a frozen
	// app-server does, once listsLeft more are answered.
	silentList bool
	listsLeft  int
	// readError, when set, is the error every thread/read answers.
	readError map[string]any
	// readsToFail, when set, is how many more thread/reads answer readError.
	readsToFail int
	// unload leaves the loaded list once a thread/loaded/list answers.
	unload string
	// experimental is set by a client that opted into the experimental API,
	// which Codex 0.131.0 needs to list a thread's turns.
	experimental bool
}

// unanswered is the result of a request the app-server never answers.
type unanswered struct{}

func New() *Server {
	return &Server{threads: make(map[string]*thread)}
}

// FailSteers makes every later turn/steer fail as one does when its turn
// ends first.
func (s *Server) FailSteers() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failSteer = true
}

// SilentSteers makes every later turn/steer reach its turn with no answer
// back, as from an app-server that took the input and stalled.
func (s *Server) SilentSteers() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.silentSteer = true
}

// FailStarts refuses every later turn/start as Codex refuses one for a
// thread that unloaded.
func (s *Server) FailStarts() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failStart = true
}

// SilentLists answers n more thread/loaded/list requests and leaves every
// later one unanswered.
func (s *Server) SilentLists(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.silentList, s.listsLeft = true, n
}

// FailReads answers every later thread/read with the JSON-RPC error
// failure, its code, message and data.
func (s *Server) FailReads(failure map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readError, s.readsToFail = failure, 0
}

// FailNextRead answers the next thread/read alone with failure.
func (s *Server) FailNextRead(failure map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readError, s.readsToFail = failure, 1
}

// UnloadAfterNextList drops thread id from the loaded list once the next
// thread/loaded/list has answered with it.
func (s *Server) UnloadAfterNextList(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unload = id
}

// LateInterrupts makes every later turn/interrupt reach its turn after the
// turn ended.
func (s *Server) LateInterrupts() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lateInterrupt = true
}

// Serve answers the requests read from in on out, until in ends.
func (s *Server) Serve(in io.Reader, out io.Writer) {
	s.mu.Lock()
	s.out = out
	s.mu.Unlock()
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64<<10), 10<<20)
	for lines.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(lines.Bytes(), &msg) != nil || msg.Method == "" {
			continue
		}
		s.mu.Lock()
		s.requests = append(s.requests, Request{Method: msg.Method, Params: msg.Params})
		result, failure := s.answer(msg.Method, msg.Params)
		if _, never := result.(unanswered); msg.ID != nil && !never {
			reply := map[string]any{"id": msg.ID}
			if msg.Method == "thread/read" && s.readError != nil {
				reply["error"] = s.readError
				if s.readsToFail > 0 {
					if s.readsToFail--; s.readsToFail == 0 {
						s.readError = nil
					}
				}
			} else if failure != "" {
				reply["error"] = map[string]any{"code": -32600, "message": failure}
			} else {
				reply["result"] = result
			}
			s.send(reply)
		}
		s.mu.Unlock()
	}
}

// answer runs under s.mu.
func (s *Server) answer(method string, raw json.RawMessage) (any, string) {
	var p struct {
		ThreadID       string `json:"threadId"`
		ExpectedTurnID string `json:"expectedTurnId"`
		ItemsView      string `json:"itemsView"`
		Capabilities   struct {
			ExperimentalAPI bool `json:"experimentalApi"`
		} `json:"capabilities"`
	}
	_ = json.Unmarshal(raw, &p)
	t := s.threads[p.ThreadID]
	switch method {
	case "initialize":
		s.experimental = p.Capabilities.ExperimentalAPI
		return map[string]any{"userAgent": "codexmock"}, ""
	case "thread/loaded/list":
		if s.silentList {
			if s.listsLeft == 0 {
				return unanswered{}, ""
			}
			s.listsLeft--
		}
		data := s.order
		if s.unload != "" {
			s.order = slices.DeleteFunc(slices.Clone(s.order), func(id string) bool { return id == s.unload })
			s.unload = ""
		}
		return map[string]any{"data": data}, ""
	case "thread/read":
		if t == nil {
			return nil, "thread not loaded: " + p.ThreadID
		}
		return map[string]any{"thread": t.json()}, ""
	case "thread/turns/list":
		if !s.experimental {
			return nil, "thread/turns/list requires experimentalApi capability"
		}
		if t == nil || len(t.turns) == 0 {
			return nil, fmt.Sprintf("thread %s is not materialized yet", p.ThreadID)
		}
		last := t.turns[len(t.turns)-1]
		items := []any{}
		if p.ItemsView != "notLoaded" {
			for _, text := range last.messages {
				items = append(items, map[string]any{"type": "agentMessage", "text": text})
			}
		}
		return map[string]any{"data": []any{map[string]any{"id": last.id, "status": last.status, "items": items}}}, ""
	case "turn/start":
		if t == nil || s.failStart {
			return nil, "thread not found: " + p.ThreadID
		}
		if n := len(t.turns); n > 0 && t.turns[n-1].status == "inProgress" {
			return map[string]any{"turn": map[string]any{"id": t.turns[n-1].id, "status": "inProgress"}}, ""
		}
		id := fmt.Sprintf("turn-%d", len(t.turns)+1)
		t.turns = append(t.turns, turn{id: id, status: "inProgress"})
		s.setStatus(t, "active")
		return map[string]any{"turn": map[string]any{"id": id, "status": "inProgress"}}, ""
	case "turn/steer":
		n := len(t.turns)
		if s.failSteer || n == 0 || t.turns[n-1].status != "inProgress" {
			return nil, "no active turn to steer"
		}
		if p.ExpectedTurnID != t.turns[n-1].id {
			return nil, "expected active turn id " + p.ExpectedTurnID
		}
		if s.silentSteer {
			return unanswered{}, ""
		}
		return map[string]any{"turnId": p.ExpectedTurnID}, ""
	case "turn/interrupt":
		last := &t.turns[len(t.turns)-1]
		s.setStatus(t, "idle")
		if s.lateInterrupt {
			// Codex 0.167.2 never answers an interrupt of a turn that ended.
			last.status = "completed"
			return unanswered{}, ""
		}
		last.status = "interrupted"
		return map[string]any{}, ""
	}
	return nil, "unsupported method " + method
}

func (t *thread) json() map[string]any {
	m := map[string]any{"id": t.id, "ephemeral": t.ephemeral, "parentThreadId": nil, "updatedAt": t.updatedAt, "status": t.status}
	if t.parent != "" {
		m["parentThreadId"] = t.parent
	}
	maps.Copy(m, t.fields)
	return m
}

// SetField sets a further field of the thread, as thread/read returns it.
func (s *Server) SetField(id, key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.threads[id]
	if t.fields == nil {
		t.fields = map[string]any{}
	}
	t.fields[key] = value
}

// send runs under s.mu, so lines never interleave.
func (s *Server) send(msg any) {
	line, _ := json.Marshal(msg)
	_, _ = s.out.Write(append(line, '\n'))
}

func (s *Server) setStatus(t *thread, typ string, flags ...string) {
	t.status = map[string]any{"type": typ}
	if typ == "active" {
		t.status["activeFlags"] = append([]string{}, flags...)
	}
	s.send(map[string]any{"method": "thread/status/changed", "params": map[string]any{"threadId": t.id, "status": t.status}})
}

// LoadThread adds a thread that was loaded before the client connected, or
// that a terminal resumed: the app-server announces neither.
func (s *Server) LoadThread(id string, ephemeral bool, parent string, updatedAt int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.threads[id] = &thread{id: id, ephemeral: ephemeral, parent: parent, updatedAt: updatedAt, status: map[string]any{"type": "idle"}}
	s.order = append(s.order, id)
}

// StartThread adds a thread and announces it, as a terminal's new thread is.
func (s *Server) StartThread(id string, ephemeral bool, parent string) {
	s.LoadThread(id, ephemeral, parent, 0)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.send(map[string]any{"method": "thread/started", "params": map[string]any{"thread": s.threads[id].json()}})
}

func (s *Server) SetStatus(id, typ string, flags ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setStatus(s.threads[id], typ, flags...)
}

// EndTurn ends the thread's last turn with status, "completed" or
// "interrupted", and the agent messages it holds.
func (s *Server) EndTurn(id, status string, messages ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.threads[id]
	if n := len(t.turns); n > 0 {
		t.turns[n-1].status, t.turns[n-1].messages = status, messages
	}
	s.setStatus(t, "idle")
}

func (s *Server) Requests(method string) []json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []json.RawMessage
	for _, r := range s.requests {
		if r.Method == method {
			out = append(out, r.Params)
		}
	}
	return out
}
