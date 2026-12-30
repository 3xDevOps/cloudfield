package acphost

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Adoption is what the keeper reported about the session a server takes
// over: the agent's initialize and session results, and the item log turn of
// the session/prompt it has in flight, zero for none. ReplayWait bounds how
// long answers wait for the keeper to send again the requests the log
// leaves unanswered.
type Adoption struct {
	Initialize json.RawMessage
	Session    json.RawMessage
	SessionID  string
	PromptTurn int64
	ReplayWait time.Duration
	// Subagents are the params of the first session/update announcing each
	// subagent session, oldest first, which the agent does not send again.
	Subagents []json.RawMessage
}

// adopt takes over the session the keeper reported. A turn the log leaves
// open goes on: its prompt's answer still reaches this session, or the
// agent's own turn still streams; neither is sent again.
func (s *Session) adopt(openTurn bool) error {
	a := s.cfg.Adopt
	var init initializeResult
	if err := json.Unmarshal(a.Initialize, &init); err != nil {
		return fmt.Errorf("acphost: adopt the agent's initialize result: %w", err)
	}
	if err := s.conn.setInfo(init); err != nil {
		return err
	}
	var res sessionResult
	if err := json.Unmarshal(a.Session, &res); err != nil || a.SessionID == "" {
		return fmt.Errorf("acphost: adopt session %q: %w", a.SessionID, errors.Join(err, errors.New("the keeper reported no session")))
	}
	s.conn.sessionID.Store(a.SessionID)
	for _, raw := range a.Subagents {
		var n struct {
			SessionID string          `json:"sessionId"`
			Update    json.RawMessage `json:"update"`
		}
		if json.Unmarshal(raw, &n) != nil {
			continue
		}
		parent, known := s.conn.parentOf(n.SessionID)
		if child, ok := parseSubagent(n.Update); known && ok && s.conn.adopt(n.SessionID, parent, child) {
			s.replayedSubagent(child)
		}
	}
	pending := PendingRequests(s.log)
	logged, ok := LoggedRequestRPCs(s.log)
	// A request can stay pending across a turn's start.
	for _, r := range pending {
		ok = ok && r.RPCID != ""
		logged[r.RPCID] = true
	}
	s.conn.loggedRequests(logged, ok)
	s.conn.reuseRequests(pending, a.ReplayWait)
	started := LastItem(s.log, KindTurnStart)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proj.omp = s.conn.Info().Name == "omp"
	if s.proj.omp {
		// The keeper can resume a batch with a follow-up to a single child.
		// Don't re-announce its recently finished siblings after a restart.
		recent, err := s.log.ReadBefore(s.openSeq+1, maxKeptTools)
		if err != nil {
			return fmt.Errorf("acphost: adopt omp subagents: %w", err)
		}
		s.proj.ompSettled = make(map[string]bool)
		for _, it := range recent {
			if it.Kind == KindReset {
				clear(s.proj.ompSettled)
			}
			if c := it.ToolCall; c != nil && c.Subagent != nil {
				s.proj.ompSettled[c.ID] = c.Status == "completed" || c.Status == "failed"
			}
		}
	}
	s.seedOptionsLocked(res)
	s.restoreStateLocked()
	s.inputsLocked()
	// A report the agent sent during the turn, before the restart, is not
	// older than the turn.
	s.turnAt = started.Time
	switch {
	case openTurn && started.Autonomous:
		s.autonomous, s.adoptedTurn, s.lastUpdate = true, true, time.Now()
		s.settleLocked()
	case openTurn && a.PromptTurn == started.Turn:
		s.turnActive = true
		s.stateLocked(TurnState{Working: true, Reason: "prompt"})
		go s.runTurn(nil, &turnAck{done: make(chan struct{}), mailWake: started.Origin == mailOrigin}, func() {})
	case openTurn:
		// The connection went away before the turn's prompt reached the keeper,
		// whose prompt, if any, is an earlier turn's.
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{Severity: "error", Title: "Turn interrupted", Description: "Cloudfield lost the connection to the agent before this turn's prompt reached it. Send it again."}})
		s.promptTurnEndedLocked("interrupted")
		s.stateLocked(TurnState{Reason: "interrupted"})
	default:
		// The background tasks the log left live still hold the session.
		s.settleLocked()
		if !s.reported.Working {
			var stop string
			last, _, _ := s.log.state()
			if started.Seq > 0 && !started.Autonomous && started.Epoch == last.Epoch {
				if end := LastItem(s.log, KindTurnEnd); end.Seq > started.Seq && end.Turn == started.Turn && end.StopReason != "error" {
					stop = end.StopReason
				}
			}
			s.stateLocked(TurnState{RestoredStop: stop})
		}
	}
	return nil
}

// restoreStateLocked takes the mode, options, commands, auth status and
// usage an adopted session last recorded, so they are not recorded again.
func (s *Session) restoreStateLocked() {
	if it := LastItem(s.log, KindModeChange); it.Mode != "" {
		s.state.Mode = it.Mode
		s.options.setCurrent("mode", it.Mode)
	}
	if it := LastItem(s.log, KindConfigOptions); present(it.ConfigOptions) {
		s.options.adopt(it.ConfigOptions)
		s.state.ConfigOptions = it.ConfigOptions
	}
	s.state.Commands = LastItem(s.log, KindCommands).Commands
	s.state.Auth = LastItem(s.log, KindAuthStatus).Auth
	s.state.Usage = LastItem(s.log, KindUsage).Usage
}

// Detach makes the end of the connection silent: no item, state, input or
// delivery callback records it, because the agent keeps running under its
// keeper and the next server process adopts the session. No turn starts after
// it. Call it before the connection ends, or after it for a session that
// Lost, whose end was as silent. It returns the prompts that waited
// for a turn to end, which the session no longer holds: the caller hands them
// to the session that adopts this one, or tells their senders.
func (s *Session) Detach() []Queued {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.detached = true
	queued := make([]Queued, len(s.queue))
	for i, q := range s.queue {
		queued[i] = Queued{q}
	}
	s.queue = nil
	return queued
}
