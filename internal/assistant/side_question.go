package assistant

import (
	"context"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// The host runs a separate, tool-free request in the adapter's container.
// It must honor cancellation and never send the prompt to the adapter.
type sideQuestionHost interface {
	AnswerAssistantSideQuestion(context.Context, runtime.ExecIdentity, string, []byte) (string, error)
}

var errSideQuestionSetup = errors.New("Open the Assistant, sign in to Claude Code and start it with Claude Code, then ask again.")

// AnswerSideQuestion borrows only the asker's live Claude Code execution
// identity and current model. It never starts an adapter: even an implicit
// agent choice could select another agent or reset a stored conversation.
// The request may overlap other questions and regular turns, but cannot
// outlive its adapter. Never forward private host or store errors to the run.
func (s *Service) AnswerSideQuestion(ctx context.Context, member domain.MemberID, prompt []byte) (string, error) {
	m := s.member(member)
	live, err := s.sideQuestionSession(ctx, m)
	if err != nil {
		return "", err
	}
	host, ok := s.cfg.Host.(sideQuestionHost)
	if !ok {
		return "", errors.New("this server does not support Assistant side questions")
	}
	ready, err := s.cfg.Host.AssistantLoginFound(member, "claude")
	if err != nil || !ready {
		return "", errSideQuestionSetup
	}

	// Register with Close, but hold no member locks during generation.
	// Join the host on cancellation before returning the caller's buffer.
	request, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	var answer string
	if !s.spawn(func() {
		defer close(done)
		// The login lookup may have overlapped a fence or adapter exit.
		m.mu.Lock()
		allowed := !m.removing && m.liveLocked() == live
		m.mu.Unlock()
		if allowed && request.Err() == nil && s.ctx.Err() == nil {
			answer, err = host.AnswerAssistantSideQuestion(request, live.exec.Identity(), live.acp.Model(), prompt)
		} else {
			err = ErrNotRunning
		}
	}) {
		return "", ErrClosed
	}
	select {
	case <-done:
	case <-s.ctx.Done():
		cancel()
	case <-live.acp.Done():
		cancel()
	}
	<-done
	current, checkErr := s.sideQuestionSession(ctx, m)
	if checkErr != nil {
		return "", checkErr
	}
	if current != live {
		return "", ErrNotRunning
	}
	if err != nil {
		return "", errors.New("Claude Code could not answer the side question; check your Assistant sign-in and try again")
	}
	return answer, nil
}

func (s *Service) sideQuestionSession(ctx context.Context, m *member) (*session, error) {
	if s.ctx.Err() != nil {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.refuseOff(ctx, m.id); err != nil {
		if errors.Is(err, ErrOff) {
			return nil, ErrOff
		}
		return nil, errors.New("could not check whether the Assistant is enabled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.removing {
		return nil, ErrRemoving
	}
	live := m.liveLocked()
	if live == nil || live.agent != "claude" {
		return nil, errSideQuestionSetup
	}
	return live, nil
}
