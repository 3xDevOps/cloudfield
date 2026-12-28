package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/present"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// presentCaller serves assistant.present on the tool socket and passes every
// other call on. No control-channel method serves it, so only the
// Assistant's own tool socket reaches it.
type presentCaller struct {
	tools.Caller
	s      *Service
	m      *member
	prompt func() (acphost.UserMessage, bool)
	level  contextLevel
}

func (s *Service) presentCaller(m *member, level contextLevel, next tools.Caller) presentCaller {
	return presentCaller{Caller: next, s: s, m: m, level: level, prompt: s.preferenceCaller(m, level, nil).prompt}
}

func (c presentCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method != protocol.MethodAssistantPresent {
		return c.Caller.Call(ctx, method, params)
	}
	level, err := c.level.Of(ctx)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()}
	}
	origin, _ := c.m.turn()
	msg, ok := c.prompt()
	svc := present.Service{Store: c.s.cfg.Store, Memory: c.s.cfg.Memory, Screens: c.s.cfg.Memory && c.s.cfg.Screens, Rules: c.s,
		Record: func(ctx context.Context, _ domain.MemberID, sc protocol.Screen) (int64, error) {
			return c.s.recordScreen(ctx, c.m, sc)
		}}
	res, perr := svc.Present(ctx, present.Call{Member: c.m.id, Caller: c.Caller, Origin: origin.AssistantOrigin, Prompt: msg, HavePrompt: ok, Level: level}, params)
	if perr != nil {
		return nil, perr
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()}
	}
	return raw, nil
}

// RecordScreens appends each screen to the member's conversation in order;
// a screen with a request id replaces the chip an earlier one drew.
func (s *Service) RecordScreens(ctx context.Context, member domain.MemberID, screens []protocol.Screen) error {
	m := s.member(member)
	for _, sc := range screens {
		if _, err := s.recordScreen(ctx, m, sc); err != nil {
			return fmt.Errorf("assistant: record screen for request %s: %w", sc.RequestID, err)
		}
	}
	return nil
}

// recordScreen puts a screen item in the member's conversation, as note
// does a notice, and returns its sequence number once the seq floor covers
// it.
func (s *Service) recordScreen(ctx context.Context, m *member, sc protocol.Screen) (seq int64, err error) {
	defer func() {
		if err == nil {
			if err = s.coverSeq(context.WithoutCancel(ctx), m, seq); err != nil {
				seq = 0
			}
		}
	}()
	write := func(live *acphost.Session) (int64, error) { return live.RecordScreen(sc) }
	if live := m.live(); live != nil {
		if seq, err = write(live.acp); !errors.Is(err, acphost.ErrClosed) {
			return seq, err
		}
	}
	m.op.Lock()
	defer m.op.Unlock()
	return s.appendLocked(ctx, m, acphost.Item{Kind: acphost.KindScreen, Screen: &sc}, write)
}
