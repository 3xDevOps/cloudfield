package acphost

import (
	"slices"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

// Spend reports the running USD cost of the agent's session and the tokens of
// the turns since the previous Spend. FromZero marks a total that counts from
// zero again: in a new session, after a Claude Code prompt that starts one, or
// below the previous total.
type Spend struct {
	InputTokens  int64
	OutputTokens int64
	Total        float64
	FromZero     bool
}

// claudeCostResets start a new Claude Code session in place of the ACP
// session's, with a running cost that counts from zero.
var claudeCostResets = []string{"/clear", "/reset", "/new"}

// resets reports a prompt that makes Claude Code start a new conversation
// under the ACP session's ID.
func (s *Session) resets(blocks []acp.ContentBlock) bool {
	if !s.cfg.ClaudeCode || len(blocks) == 0 || blocks[0].Text == nil {
		return false
	}
	words := strings.Fields(blocks[0].Text.Text)
	return len(words) > 0 && slices.Contains(claudeCostResets, words[0])
}

// clearedLocked reports a new conversation when the prompt asking for it is
// sent, not answered: a reset the agent applied is not answered when its
// turn fails or the session detaches.
func (s *Session) clearedLocked() {
	if s.cfg.OnCleared != nil {
		s.callback(s.cfg.OnCleared)
	}
}

func (s *Session) turnEndClearedLocked() {
	if s.clearAtTurnEnd {
		s.clearAtTurnEnd = false
		s.clearedLocked()
	}
}

// reportSpendLocked reports a total the agent reported since the previous
// Spend. Tokens without one are dropped, so a run whose agent reports no cost
// stays unmetered instead of free.
func (s *Session) reportSpendLocked() {
	sp, due := s.spend, s.spendDue
	s.spend, s.spendDue = Spend{Total: sp.Total}, false
	if due && s.cfg.OnSpend != nil {
		s.callback(func() { s.cfg.OnSpend(sp) })
	}
}
