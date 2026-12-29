package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// Prepare must replace the container, sanitize the home and verify the
// member's Claude sign-in just as for a new turn. Answer runs only the
// tool-free CLI in that container and must honor cancellation.
type sideQuestionHost interface {
	PrepareAssistantSideQuestion(context.Context, domain.MemberID) (runtime.ExecIdentity, error)
	AnswerAssistantSideQuestion(context.Context, runtime.ExecIdentity, string, []byte) (string, error)
}

var (
	errSideQuestionSetup  = errors.New("open the Assistant and start a conversation with Claude Code, then ask again")
	errSideQuestionBusy   = errors.New("the Assistant is busy; wait for it to finish and ask again")
	errSideQuestionFailed = errors.New("the Assistant could not answer the side question; private account diagnostics are not shared here")
	errSideQuestionCLI    = errors.New("the Assistant's Claude Code CLI failed to answer; private diagnostics are not shared here")
)

// blockSideQuestions interrupts a side question or a one-off, even one that
// holds op through a cold install. The returned function lifts just this
// caller's block.
func (m *member) blockSideQuestions(reason error) func() {
	m.mu.Lock()
	m.sideBlocks++
	if m.sideCancel != nil {
		m.sideCancel(reason)
	}
	if m.oneOff != nil {
		m.oneOff.stop(reason)
	}
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		m.sideBlocks--
		m.mu.Unlock()
	}
}

// AnswerSideQuestion reserves the same locks as a turn, without waiting
// behind one or entering the prompt queue. Close cancels the request and
// joins it via op. No store, issuer or CLI diagnostics go to the shared run.
func (s *Service) AnswerSideQuestion(ctx context.Context, id domain.MemberID, prompt []byte) (string, error) {
	host, ok := s.cfg.Host.(sideQuestionHost)
	if !ok {
		return "", errors.New("this server does not support Assistant side questions")
	}
	m := s.member(id)
	if !m.queue.TryLock() {
		return "", errSideQuestionBusy
	}
	defer m.queue.Unlock()
	if !m.op.TryLock() {
		return "", errSideQuestionBusy
	}
	defer m.op.Unlock()
	if m.removing {
		return "", ErrRemoving
	}
	m.mu.Lock()
	if m.sideBlocks != 0 || m.running != "" || m.starting || m.installing {
		m.mu.Unlock()
		return "", errSideQuestionBusy
	}
	request, cancel := context.WithCancelCause(ctx)
	m.sideCancel = cancel
	live := m.sess
	m.mu.Unlock()
	stop := context.AfterFunc(s.ctx, func() { cancel(ErrClosed) })
	defer func() {
		stop()
		m.mu.Lock()
		m.sideCancel = nil
		m.mu.Unlock()
		cancel(nil)
	}()

	answer, err := s.sideQuestionLocked(request, m, live, host, prompt)
	switch {
	case s.ctx.Err() != nil:
		return "", ErrClosed
	case request.Err() != nil:
		if ctx.Err() != nil {
			return "", context.Cause(ctx)
		}
		return "", context.Cause(request)
	}
	return answer, err
}

func (s *Service) sideQuestionLocked(ctx context.Context, m *member, live *session, host sideQuestionHost, prompt []byte) (string, error) {
	if ctx.Err() != nil || s.ctx.Err() != nil {
		return "", ErrClosed
	}
	settings, err := s.cfg.Store.AssistantSettings(ctx, m.id)
	if err != nil {
		return "", errSideQuestionFailed
	}
	if settings.Off {
		return "", ErrOff
	}
	row, err := s.stored(ctx, m.id)
	if err != nil {
		return "", errSideQuestionFailed
	}
	if row.Agent != "" && row.Agent != "claude" || live != nil && live.agent != "claude" {
		return "", errSideQuestionSetup
	}
	waiting, err := s.cfg.Store.AssistantQueue(ctx, m.id, protocol.AssistantQueueQueued, protocol.AssistantQueueRunning)
	if err != nil {
		return "", errSideQuestionFailed
	}
	if len(waiting) != 0 {
		return "", errSideQuestionBusy
	}
	// As in Status, a signed-in member may be idle without an adapter or
	// even a first conversation. Never use ensure: loading a lost harness
	// session there can replace it, and resolving another agent can reset it.
	agents, err := s.agents(ctx, m.id)
	if err != nil {
		return "", errSideQuestionSetup
	}
	agent, err := resolve(agents, "", row.Agent)
	if err != nil || agent != "claude" {
		return "", errSideQuestionSetup
	}
	model := row.DefaultModel
	if settings.ModelAgent == "claude" && settings.Model != "" {
		model = settings.Model
	}
	if live != nil {
		if live.generation != row.Generation || live.identity != row.ExecIdentity || live != m.live() {
			return "", errSideQuestionBusy
		}
		if working(live.acp.State()) {
			return "", errSideQuestionBusy
		}
		model = live.acp.Model()
		if err = s.stop(ctx, m); err != nil {
			return "", errSideQuestionFailed
		}
	} else if err = s.stopStale(ctx, m, row); err != nil {
		return "", errSideQuestionFailed
	}
	if ctx.Err() != nil || s.ctx.Err() != nil {
		return "", errSideQuestionFailed
	}
	start, cancel := context.WithTimeout(ctx, startTimeout)
	identity, err := host.PrepareAssistantSideQuestion(start, m.id)
	startErr := start.Err()
	cancel()
	if err != nil {
		// Only the files limit's measured sizes are shared; other
		// preparation errors can hold private account details.
		if filesErr, ok := errors.AsType[*scheduler.AssistantFilesError](err); ok {
			return "", filesErr
		}
		// Preparation can refuse an active sign-in. Never tear it down.
		return "", errSideQuestionFailed
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), turnOffTimeout)
		defer cancel()
		if stopErr := s.cfg.Host.StopAssistantContainers(cleanup, m.id); stopErr != nil {
			slog.Warn("assistant: remove the side question container", "member", m.id, "error", stopErr)
		}
	}()
	if startErr != nil || identity.ContainerID == "" || ctx.Err() != nil || s.ctx.Err() != nil {
		return "", errSideQuestionFailed
	}
	if live != nil && identity.ContainerID == live.exec.Identity().ContainerID {
		return "", errSideQuestionFailed
	}
	answer, err := host.AnswerAssistantSideQuestion(ctx, identity, model, prompt)
	if err != nil {
		// Provider errors and stderr may contain private account details or
		// the prompt itself. Only disclose the failure stage to the session.
		slog.Warn("assistant: side question failed", "member", m.id, "error_type", fmt.Sprintf("%T", err))
		return "", errSideQuestionCLI
	}
	return answer, nil
}

// working reports whether the adapter in state st works, waits on a person
// or is closed, so nothing else may take its container.
func working(st acphost.State) bool {
	return st.Closed || st.TurnInFlight || st.Background || st.SubagentWorking || st.ToolsOpen || st.Compacting ||
		st.WakeupPending || st.Queued != 0 || len(st.Tasks) != 0 || len(st.Pending) != 0
}
