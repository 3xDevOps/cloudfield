package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberrule"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscan"
)

const notPersonsTurn = "Rules come only from your own message in the Cloudfield app."

// ruleTurn counts the rule requests of one message.
type ruleTurn struct {
	turn int64
	n    int
}

// SaveRuleRequest decides a rule request of the present tool. A request
// that passes every check parks for the person's Save rule unless the
// context level is person or server and memory is on outside a temporary
// chat; Reason then says what parked it. Nothing is written here: the
// person's tap saves it through assistant.memory.rules.add.
func (s *Service) SaveRuleRequest(ctx context.Context, member domain.MemberID, prompt acphost.UserMessage, havePrompt bool,
	origin protocol.AssistantOrigin, _ string, raw json.RawMessage) (protocol.PresentRuleResult, error) {
	refused := func(reason string) protocol.PresentRuleResult {
		return protocol.PresentRuleResult{State: protocol.PresentRefused, Reason: reason}
	}
	if origin.Door == protocol.AssistantDoorConnector || !havePrompt {
		return refused(notPersonsTurn), nil
	}
	body, err := memberrule.ParseRuleBody(raw)
	if err != nil {
		return refused(err.Error()), nil
	}
	if _, err = quoted(prompt.Text, body.Words); err != nil {
		return refused(errText(err)), nil
	}
	reason := ""
	if body.Reason != nil {
		reason = body.Reason.Summary
		if body.Reason.Quote != "" {
			if _, err = quoted(prompt.Text, body.Reason.Quote); err != nil {
				return refused("reason.quote: " + errText(err)), nil
			}
			reason = body.Reason.Quote
		}
	}
	if hits := secretscan.Scan("", []byte(body.Words+"\n"+reason)); len(hits) > 0 {
		return refused(fmt.Sprintf("rule refused: it looks like a secret (gitleaks rule %s); rules never hold credentials", hits[0].Kind)), nil
	}
	if err = memberrule.CheckDirection(body.Direction); err != nil {
		return refused(err.Error()), nil
	}
	m := s.member(member)
	m.settings.Lock()
	defer m.settings.Unlock()
	if m.rules.turn != prompt.Turn {
		m.rules = ruleTurn{turn: prompt.Turn}
	}
	if m.rules.n >= maxSavesPerTurn {
		return refused(fmt.Sprintf("one message saves at most %d rules; ask the member which to keep", maxSavesPerTurn)), nil
	}
	shown, err := memberrule.ShapeOf(body)
	if err != nil {
		return refused(err.Error()), nil
	}
	m.rules.n++
	sentence, err := s.writeSentence(ctx, member, shown)
	if err != nil {
		return protocol.PresentRuleResult{}, err
	}
	parkedBy, err := s.parkedBy(ctx, member)
	if err != nil {
		return protocol.PresentRuleResult{}, err
	}
	return protocol.PresentRuleResult{State: protocol.PresentParked, Enforcement: shown.Enforcement, Sentence: sentence, Reason: parkedBy}, nil
}

// writeSentence is shown's sentence with the names the member's saved
// rules show.
func (s *Service) writeSentence(ctx context.Context, member domain.MemberID, shown memberrule.Shown) (string, error) {
	if shown.Predicate == nil {
		return "", nil
	}
	var names memberrule.Names
	if s.cfg.Rules != nil {
		var err error
		if names, err = memberrule.NamesFor(ctx, s.cfg.Rules, member, shown.Scope); err != nil {
			return "", err
		}
	}
	return memberrule.Sentence(shown.Predicate, shown.Scope, names), nil
}

// parkedBy is why a valid rule request waits for Save rule: a temporary
// chat, then memory off, then the context level.
func (s *Service) parkedBy(ctx context.Context, member domain.MemberID) (string, error) {
	row, err := s.stored(ctx, member)
	if err != nil {
		return "", err
	}
	if row.Temporary {
		return protocol.ParkedByTemporary, nil
	}
	if s.cfg.Preferences != nil {
		on, perr := s.cfg.Preferences.Enabled(ctx, member)
		if perr != nil {
			return "", perr
		}
		if !on {
			return protocol.ParkedByMemoryOff, nil
		}
	}
	return protocol.ParkedByLevel, nil
}

func errText(err error) string {
	var perr *protocol.Error
	if errors.As(err, &perr) {
		return perr.Message
	}
	return strings.TrimSpace(err.Error())
}
