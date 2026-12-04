package acphost

import (
	"bytes"
	"cmp"
	"encoding/json"
	"math"
	"strings"
)

// subagentChild is what one subagent_spawned, subagent_state_update or
// draft subagent_update says about a child session. A nil label and an
// empty Status leave the recorded value unchanged.
type subagentChild struct {
	ID string
	// Launch is the tool call id the child's items name as their parent.
	Launch string
	// ToolCall says Launch is the agent's own tool call (Cursor's task
	// call), not an id Aether made up.
	ToolCall bool
	// Announces is set for an update that can introduce the child.
	Announces bool

	Title, Type, Description, Prompt *string
	Status                           string
	// Ended is set for a state that ends the child's turn, Stopped for one
	// that ends it cancelled.
	Ended, Stopped bool
}

// parseSubagent reads a subagent update. It reports false for any other
// update and for one whose launch id would not fit a link.
func parseSubagent(raw json.RawMessage) (subagentChild, bool) {
	var c subagentChild
	if !bytes.Contains(raw, []byte(`"subagent_`)) {
		return c, false
	}
	var u struct {
		Kind              string          `json:"sessionUpdate"`
		SessionID         string          `json:"sessionId"`
		SubagentSessionID string          `json:"subagentSessionId"`
		Name              *string         `json:"name"`
		Task              *string         `json:"task"`
		Prompt            *string         `json:"prompt"`
		Title             json.RawMessage `json:"title"`
		Description       json.RawMessage `json:"description"`
		State             json.RawMessage `json:"state"`
		Meta              struct {
			Cursor struct {
				ToolCallID string `json:"toolCallId"`
			} `json:"cursor"`
		} `json:"_meta"`
	}
	if json.Unmarshal(raw, &u) != nil {
		return c, false
	}
	switch u.Kind {
	case "subagent_spawned":
		c.ID, c.Announces, c.Status = u.SubagentSessionID, true, "in_progress"
		c.Prompt = cmp.Or(u.Prompt, u.Task)
		// Cursor sends the subagent type as the name.
		if u.Meta.Cursor.ToolCallID != "" {
			c.Type = u.Name
		} else {
			c.Title = u.Name
		}
	case "subagent_state_update":
		c.ID = u.SubagentSessionID
		var state string
		if json.Unmarshal(u.State, &state) == nil {
			c.Status = subagentStatus(state, "")
			c.Ended = state == "completed" || state == "failed" || state == "cancelled"
			c.Stopped = state == "cancelled"
		}
	case "subagent_update":
		c.ID, c.Announces = u.SessionID, true
		c.Title, c.Description = patchedString(u.Title), patchedString(u.Description)
		var state struct {
			State      string `json:"state"`
			StopReason any    `json:"stopReason"`
		}
		if json.Unmarshal(u.State, &state) == nil {
			stop, _ := state.StopReason.(string)
			c.Status = subagentStatus(state.State, stop)
			c.Ended = state.State == "idle" || state.State == "completed" || state.State == "failed"
			c.Stopped = state.State == "idle" && stop == "cancelled"
		}
	default:
		return c, false
	}
	c.Launch = "subagent:" + c.ID
	if id := u.Meta.Cursor.ToolCallID; id != "" {
		c.Launch, c.ToolCall = id, true
	}
	return c, c.ID != "" && len(c.Launch) <= maxLinkBytes
}

// restoredSubagent labels a child a restart finds announced: a subagent
// update session/load replays, or one the keeper reported on adoption,
// both from the session parent names. label takes a child the item log
// holds from its launch call, attribution closed. A child the log does not
// hold keeps attribution open on adoption, where the keeper still sends its
// announcement and task, and closed on load, which replays every message
// again.
func (s *Session) restoredSubagent(parent string, c subagentChild, adopted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, known := s.proj.labels[c.Launch]
	l, ok := s.proj.label(c)
	if !ok || known {
		return
	}
	l.parent = parent
	l.tasked = l.tasked || !adopted
	s.proj.labels[c.Launch] = l
}

// loggedLaunchLocked finds the newest record of a launch call in the item
// log. The first call reads the log once, backwards, for every launch call;
// a launch the session writes later is labelled already.
func (s *Session) loggedLaunchLocked(launch string) (ToolCall, bool) {
	if s.launches == nil {
		s.launches = map[string]ToolCall{}
		for before := int64(math.MaxInt64); ; {
			items, err := s.log.ReadBefore(before, 512)
			if err != nil || len(items) == 0 {
				break
			}
			for i := len(items) - 1; i >= 0; i-- {
				tc := items[i].ToolCall
				if items[i].Kind != KindToolCall || tc == nil || tc.Subagent == nil {
					continue
				}
				if _, seen := s.launches[tc.ID]; !seen {
					s.launches[tc.ID] = *tc
				}
			}
			before = items[0].Seq
		}
	}
	tc, ok := s.launches[launch]
	return tc, ok
}

// patchedString reads a draft patch field: nil when omitted, empty when
// null, which clears it.
func patchedString(raw json.RawMessage) *string {
	var s *string
	if raw == nil || json.Unmarshal(raw, &s) != nil {
		return nil
	}
	if s == nil {
		s = new(string)
	}
	return s
}

// subagentStatus maps a child's state to its launch call's status. A
// cancelled child leaves it in progress, marked stopped: a later message can
// wake the child. Unknown, which codex-acp sends when it loses sight of a
// thread, is no evidence of work and changes nothing.
func subagentStatus(state, stop string) string {
	switch state {
	case "running", "requires_action":
		return "in_progress"
	case "completed":
		return "completed"
	case "failed":
		return "failed"
	case "idle":
		switch {
		case stop == "cancelled":
			return ""
		case stop == "error" || stop == "refusal" || strings.HasPrefix(stop, "max_"):
			return "failed"
		}
		return "completed"
	}
	return ""
}
