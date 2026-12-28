package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// modelTimeout bounds setting the model, so an adapter that does not
// answer holds no prompt behind it.
var modelTimeout = 30 * time.Second

// modelUnchecked is a session's applied choice before applyModel first ran.
const modelUnchecked = "\x00unchecked"

// ErrUnknownModel means a model choice names a model its agent does not list.
var ErrUnknownModel = errors.New("assistant: unknown model")

// checkModel refuses model unless agent.models lists it for agent, as the
// launch model picker shows it; "" is the agent's default.
func (s *Service) checkModel(ctx context.Context, id domain.MemberID, agent, model string) error {
	if model == "" {
		return nil
	}
	if err := domain.ValidModel(model); err != nil {
		return fmt.Errorf("%w: %w", ErrUnknownModel, err)
	}
	if agent == "" {
		return fmt.Errorf("%w: model_agent must name the agent model %q is for", ErrUnknownModel, model)
	}
	params, err := json.Marshal(protocol.AgentModelsParams{Name: agent})
	if err != nil {
		return fmt.Errorf("assistant: encode the model list request: %w", err)
	}
	raw, perr := s.cfg.Caller(id).Call(ctx, protocol.MethodAgentModels, params)
	if perr != nil {
		return fmt.Errorf("assistant: list the models of %s: %w", agent, perr)
	}
	var listed protocol.AgentModelsResult
	if err = json.Unmarshal(raw, &listed); err != nil {
		return fmt.Errorf("assistant: decode the models of %s: %w", agent, err)
	}
	ids := make([]string, 0, len(listed.Models))
	for _, offered := range listed.Models {
		ids = append(ids, offered.ID)
	}
	if slices.Contains(ids, model) {
		return nil
	}
	if len(ids) == 0 {
		reason := "it lists none"
		if listed.Error != "" {
			reason = listed.Error
		}
		return fmt.Errorf("%w: %q cannot be checked against the models of %s: %s", ErrUnknownModel, model, agent, reason)
	}
	if listed.Error != "" {
		return fmt.Errorf("%w: %s does not offer %q in the list it last gave (%s), and listing it again failed: %s", ErrUnknownModel, agent, model,
			strings.Join(ids, ", "), listed.Error)
	}
	return fmt.Errorf("%w: %s does not offer %q; it offers %s", ErrUnknownModel, agent, model, strings.Join(ids, ", "))
}

// errModelReopen means the member chose another model for an adapter that
// runs the one it started on until it stops.
var errModelReopen = errors.New("assistant: the chosen model needs a new adapter")

// applyModel gives live the member's model choice for its agent, once per
// adapter and choice: the chosen model, or with none the agent's default
// for the harness session, which a loaded session may not be running. It
// does not check the choice against the agent's list: a model the agent
// refuses gets its error. A failure is noted in the conversation, once
// until a choice applies, the choice changes or a new conversation starts,
// and the turn goes on with the model the agent runs. A sandboxed Codex
// adapter runs the model it started on instead: another choice returns
// errModelReopen, no choice keeps the model it started on, and an
// unreadable setting or a refused model refuses the turn. The caller holds
// m.op.
func (s *Service) applyModel(ctx context.Context, m *member, live *session) error {
	pinned := s.cfg.Sandbox && live.agent == "codex"
	st, err := s.cfg.Store.AssistantSettings(ctx, m.id)
	if err != nil {
		if pinned {
			return fmt.Errorf("assistant: read your model setting: %w", err)
		}
		s.noteModel(m, live, "\x00read", fmt.Sprintf("Reading your model setting failed, so the assistant answers on %s: %v", runningOn(live), err))
		return nil
	}
	want := ""
	if st.ModelAgent == live.agent {
		want = st.Model
	}
	if choice := st.ModelAgent + "\x00" + st.Model; choice != m.modelChoice {
		m.modelChoice, m.modelNoted = choice, ""
	}
	if pinned && want != live.pinned {
		return errModelReopen
	}
	if want == live.model {
		return nil
	}
	if !pinned {
		live.model = want
	}
	target := want
	if target == "" && !pinned {
		target = live.defaultModel
	}
	if target == "" || live.acp.Model() == target {
		live.model, m.modelNoted = want, ""
		return nil
	}
	setCtx, cancel := context.WithTimeout(ctx, modelTimeout)
	err = live.acp.SetModel(setCtx, target)
	cancel()
	if err != nil {
		if pinned {
			return fmt.Errorf("assistant: Codex did not take %q, the model it started on: %w", target, err)
		}
		chosen := "the agent's default model"
		if want != "" {
			chosen = strconv.Quote(want)
		}
		s.noteModel(m, live, live.agent+"\x00"+want, fmt.Sprintf("Setting %s failed, so the assistant answers on %s: %v", chosen, runningOn(live), err))
		return nil
	}
	live.model, m.modelNoted = want, ""
	return nil
}

// noteModel records body as an error notice in live's conversation unless
// the last one noted had the same key.
func (s *Service) noteModel(m *member, live *session, key, body string) {
	if m.modelNoted == key {
		return
	}
	if err := live.acp.Notice("error", "Model not set", body); err != nil {
		slog.Warn("assistant: record the model notice", "member", m.id, "notice", body, "error", err)
		return
	}
	m.modelNoted = key
}

// runningOn names the model live runs; Claude Code's adapter reports its
// default as "default".
func runningOn(live *session) string {
	if current := live.acp.Model(); current != "" && current != "default" {
		return strconv.Quote(current)
	}
	return "the agent's default model"
}
