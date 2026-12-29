package assistant

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// levelSource resolves a tool reply's sources through the session trees
// and members the store holds.
type levelSource struct{ s *Service }

func (l levelSource) Resolve(ctx context.Context, member domain.MemberID, src tools.Source) (contextlevel.Seen, error) {
	r := l.s.cfg.Levels
	st := contextlevel.State{Level: contextlevel.Server, ReadLevel: contextlevel.Server}
	if src.Fixed != 0 {
		st = contextlevel.Combine(st, contextlevel.Seen{Level: src.Fixed})
	}
	runs := make([]*domain.Run, 0, len(src.Runs))
	for _, id := range src.Runs {
		run, err := l.run(ctx, id)
		if err != nil {
			return contextlevel.Seen{}, err
		}
		runs = append(runs, run)
	}
	seen, err := r.Runs(ctx, member, runs)
	if err != nil {
		return contextlevel.Seen{}, err
	}
	st = contextlevel.Combine(st, seen)
	authors := make([]contextlevel.Author, 0, len(src.Authors))
	for _, a := range src.Authors {
		ca := contextlevel.Author{Member: a.Member, Connector: a.Connector, Assistant: a.Assistant}
		if a.Run != "" {
			if ca.Run, err = l.run(ctx, a.Run); err != nil {
				return contextlevel.Seen{}, err
			}
		}
		authors = append(authors, ca)
	}
	if seen, err = r.Authors(ctx, member, authors); err != nil {
		return contextlevel.Seen{}, err
	}
	st = contextlevel.Combine(st, seen)
	return contextlevel.Seen{Level: st.Level, Trees: st.Trees, Several: st.Several}, nil
}

// run is session id, nil when it is gone.
func (l levelSource) run(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	run, err := l.s.cfg.Store.GetRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read session %s: %w", id, err)
	}
	return run, nil
}

// openContext opens the context of the conversation row holds, which
// agent's session serves on srv. A Claude Code session with the sandbox on
// offers no tool but Cloudfield's, so its context starts at server; any
// other, and a conversation resumed with no stored context, starts at
// outside. A stored context keeps its state, except that with the sandbox
// on any agent but Claude Code lowers it to outside: the context's level
// matches the agent that runs in it.
func (s *Service) openContext(ctx context.Context, srv *tools.Server, member domain.MemberID, agent string, row *store.AssistantSession) error {
	ref := contextlevel.Ref{Member: member, Kind: contextlevel.KindConversation, Generation: row.Generation}
	s.levelTools(srv, ref)
	if srv.Levels == nil {
		return nil
	}
	start := contextlevel.Seen{Level: contextlevel.Outside, Method: "start"}
	if s.cfg.Sandbox && agent == "claude" && (row.Agent != agent || row.HarnessSessionID == "") {
		start.Level = contextlevel.Server
	}
	if err := s.cfg.Contexts.Open(ctx, ref, start); err != nil {
		return fmt.Errorf("assistant: open the conversation's context: %w", err)
	}
	if s.cfg.Sandbox && agent != "claude" {
		if _, err := s.cfg.Contexts.Lower(ctx, ref, start); err != nil {
			return fmt.Errorf("assistant: open the conversation's context: %w", err)
		}
	}
	return nil
}

// levelTools gives srv the member's contexts, named by ref.
func (s *Service) levelTools(srv *tools.Server, ref contextlevel.Ref) {
	if s.cfg.Contexts == nil || s.cfg.Levels == nil {
		return
	}
	srv.Levels, srv.Resolver, srv.LevelGate = s.cfg.Contexts, levelSource{s}, s.cfg.Sandbox
	srv.Ref = func() contextlevel.Ref { return ref }
}

// connectorPrompt lowers the conversation at generation by a connector's
// prompt, whose reply leaves Cloudfield. With the level gate on it refuses
// the prompt once a read took what the conversation has read below
// server, naming that read.
func (s *Service) connectorPrompt(ctx context.Context, member domain.MemberID, generation int64, origin Origin) error {
	if origin.Door != protocol.AssistantDoorConnector || s.cfg.Contexts == nil || s.cfg.Levels == nil {
		return nil
	}
	ref := contextlevel.Ref{Member: member, Kind: contextlevel.KindConversation, Generation: generation}
	st, err := s.cfg.Contexts.Current(ctx, ref)
	if err != nil {
		return fmt.Errorf("assistant.ask: read what this conversation has read: %w", err)
	}
	if s.cfg.Sandbox && st.ReadLevel < contextlevel.Server {
		drops, dropsErr := s.cfg.Contexts.Drops(ctx, ref)
		if dropsErr != nil {
			return fmt.Errorf("assistant.ask: read what this conversation has read: %w", dropsErr)
		}
		refusal := &readLevelError{level: st.ReadLevel, client: origin.Client}
		for _, d := range drops {
			if d.Kind == contextlevel.DropRead && d.Level == st.ReadLevel {
				refusal.method = d.Method
			}
		}
		return refusal
	}
	if _, err = s.cfg.Contexts.Lower(ctx, ref, contextlevel.Seen{Level: contextlevel.Outside, Method: "prompt:connector", Prompt: true}); err != nil {
		return fmt.Errorf("assistant.ask: record the connector's prompt in this conversation: %w", err)
	}
	return nil
}

// viewPrompt lowers the conversation at generation by view, which a
// prompt carries to the agent, as the view tool's reply of it would.
func (s *Service) viewPrompt(ctx context.Context, member domain.MemberID, generation int64, view *protocol.AssistantViewContext) error {
	if view == nil || s.cfg.Contexts == nil || s.cfg.Levels == nil {
		return nil
	}
	seen, err := levelSource{s}.Resolve(ctx, member, tools.ViewSource(view))
	if err == nil {
		seen.Method, seen.Prompt = "prompt:view", true
		ref := contextlevel.Ref{Member: member, Kind: contextlevel.KindConversation, Generation: generation}
		_, err = s.cfg.Contexts.Lower(ctx, ref, seen)
	}
	if err != nil {
		return fmt.Errorf("assistant: the prompt was not sent: recording the page it carries in this conversation failed: %w", err)
	}
	return nil
}

// readLevelError refuses a connector's prompt to a conversation that read
// text below server; it is ErrConversationRead.
type readLevelError struct {
	level          contextlevel.Level
	method, client string
}

func (e *readLevelError) Error() string {
	what := "text from outside your team"
	switch e.level {
	case contextlevel.Team:
		what = "a teammate's words"
	case contextlevel.Own:
		what = "your sessions"
	}
	if e.method != "" {
		what += " (" + e.method + ")"
	}
	return fmt.Sprintf("assistant.ask: this conversation has read %s; start a new conversation in Cloudfield to ask from %s", what, e.client)
}

func (e *readLevelError) Is(target error) bool { return target == ErrConversationRead }
