package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
)

// ErrOff refuses what would start a member's assistant while they have it
// turned off.
var ErrOff = errors.New("the assistant is off: turn on Settings → Assistant → Use the Assistant to use it")

// turnOffTimeout bounds stopping the assistant and destroying its
// containers once the switch is stored off.
const turnOffTimeout = 2 * time.Minute

// refuseOff returns ErrOff while the member has the assistant off.
func (s *Service) refuseOff(ctx context.Context, id domain.MemberID) error {
	st, err := s.cfg.Store.AssistantSettings(ctx, id)
	if err != nil {
		return fmt.Errorf("assistant: %w", err)
	}
	if st.Off {
		return ErrOff
	}
	return nil
}

// SetSettings applies p. When p turns the assistant off it then stops the
// member's adapter, ending a turn that runs, withdraws the cards nothing has
// started, so no push announces them and none runs, and destroys the container
// the assistant ran in and the one kept ready for the next start; the
// conversation stays. Turning it on starts nothing.
func (s *Service) SetSettings(ctx context.Context, id domain.MemberID, p protocol.AssistantSettingsParams) (protocol.AssistantSettings, error) {
	if p.UseAssistant == nil {
		return s.setSettings(ctx, id, p)
	}
	m := s.member(id)
	select {
	case m.switching <- struct{}{}:
		defer func() { <-m.switching }()
	case <-ctx.Done():
		return protocol.AssistantSettings{}, ctx.Err()
	}
	if *p.UseAssistant {
		return s.setSettings(ctx, id, p)
	}
	defer m.blockSideQuestions(ErrOff)()
	// A request that ends once "off" is stored must not leave the
	// assistant running behind it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnOffTimeout)
	defer cancel()
	out, err := s.setSettings(ctx, id, p)
	if err != nil {
		return out, err
	}
	if s.cfg.CancelWake != nil {
		err = s.cfg.CancelWake(ctx, id, wake.ErrTurnedOff)
	}
	if err = errors.Join(err, s.turnOff(ctx, id)); err != nil {
		return protocol.AssistantSettings{}, fmt.Errorf("the assistant is off, but stopping it failed: %w", err)
	}
	return out, nil
}

// turnOff destroys the member's containers first, without m.op: a cold
// sign-in or start holds m.op through its install, and losing its
// container ends it. Then it withdraws the cards nothing has started, under
// m.raising: a call that read the switch before it was stored has stored
// its card by then, and a later one raises none. Then, under m.op, a start that read the setting before
// it changed has finished and is stopped, the cards nothing has started are
// withdrawn and its containers destroyed again; every later start refuses. The
// daily cards it withdrew each leave a line. A failed step does
// not skip the others.
func (s *Service) turnOff(ctx context.Context, id domain.MemberID) error {
	first := s.cfg.Host.StopAssistantContainers(ctx, id)
	m := s.member(id)
	m.raising.Lock()
	lines, withdrawn := s.withdrawAll(ctx, m, ErrOff)
	m.raising.Unlock()
	m.op.Lock()
	defer m.op.Unlock()
	// Waiting for m.op through an install must not spend the deadline of
	// the steps that follow.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnOffTimeout)
	defer cancel()
	errs := []error{first, withdrawn, s.forgetRemovedAdapter(ctx, id, s.stop(ctx, m))}
	rows, err := s.cfg.Store.AssistantCards(ctx, id, protocol.AssistantCardPending, protocol.AssistantCardApproved)
	if err != nil {
		errs = append(errs, fmt.Errorf("list the cards to withdraw: %w", err))
	}
	for _, row := range rows {
		moved, werr := s.withdrawCard(ctx, m, row.ID, ErrOff)
		errs = append(errs, werr)
		if moved {
			lines = append(lines, withdrawnLines(row, ErrOff)...)
		}
	}
	errs = append(errs, s.recordLinesLocked(ctx, m, lines))
	return errors.Join(append(errs, s.cfg.Host.StopAssistantContainers(ctx, id))...)
}

// prepare keeps a container ready for the member's next start unless they
// turned the assistant off. It reads the setting again once the container
// is ready: a turn-off that found nothing because this one was not made
// yet finds the setting changed here, and the containers are destroyed.
func (s *Service) prepare(ctx context.Context, id domain.MemberID) error {
	if err := s.refuseOff(ctx, id); errors.Is(err, ErrOff) {
		return nil
	} else if err != nil {
		return err
	}
	if err := s.cfg.Host.PrepareAssistantContainer(ctx, id); err != nil {
		return err
	}
	err := s.refuseOff(ctx, id)
	if errors.Is(err, ErrOff) {
		return s.cfg.Host.StopAssistantContainers(ctx, id)
	}
	return err
}

// forgetRemovedAdapter clears the recorded adapter once the runtime has no
// container or VM for it: removing that ended the adapter, though stopping
// it, which asks the removed container, failed. Otherwise stopErr stands.
func (s *Service) forgetRemovedAdapter(ctx context.Context, id domain.MemberID, stopErr error) error {
	row, err := s.cfg.Store.GetAssistantSession(ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && row.ExecIdentity == "" {
		return stopErr
	}
	if err != nil {
		return errors.Join(stopErr, fmt.Errorf("read the recorded adapter: %w", err))
	}
	var identity runtime.ExecIdentity
	if err = json.Unmarshal([]byte(row.ExecIdentity), &identity); err != nil || identity.ContainerID == "" {
		return stopErr
	}
	if removed, removedErr := s.cfg.Host.AssistantContainerRemoved(ctx, identity.ContainerID); removedErr != nil || !removed {
		return stopErr
	}
	if err = s.cfg.Store.ClearAssistantExec(ctx, id, row.Generation, row.ExecIdentity); err != nil {
		return errors.Join(stopErr, fmt.Errorf("assistant: forget the removed adapter: %w", err))
	}
	return nil
}
