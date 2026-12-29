package present

import (
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Replaced is the screen item that replaces rule request r's chip once its
// state changed after it was shown: saved by Save rule or Enforce this
// (shown, with the saved rule), undone (withdrawn), forgotten (closed) or
// dismissed before it was saved (dismissed). Only a saved chip carries
// words, and a forgotten one names no rule.
func Replaced(r store.PresentRequest, state, ruleID string, rule *protocol.ScreenRule) protocol.Screen {
	sc := protocol.Screen{RequestID: r.ID, Kind: protocol.ScreenRuleKind, State: state, WorkspaceID: r.WorkspaceID, RuleID: ruleID, Replaces: true}
	switch state {
	case protocol.PresentShown:
		if rule != nil {
			sc.Rule = &protocol.ScreenRule{Words: rule.Words, Sentence: rule.Sentence, Enforcement: rule.Enforcement}
		}
	case protocol.PresentClosed:
		sc.RuleID = ""
	}
	return sc
}
