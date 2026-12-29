package assistant

import (
	"context"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
)

// WakeRunner runs the turns the Assistant starts on its own as one-offs of
// the member's Assistant: it is the wake consumer's Runner and Agents.
type WakeRunner struct{ S *Service }

// RunOneOff runs spec as a one-off of the wake door, offering only its
// methods, with the Assistant's own instructions.
func (r WakeRunner) RunOneOff(ctx context.Context, member domain.MemberID, spec wake.Spec) (wake.Result, error) {
	res, err := r.S.RunOneOff(ctx, member, OneOffSpec{Kind: OneOffWake, Ref: spec.Batch, Origin: WakeOrigin(spec.Batch),
		Prompt: spec.Prompt, Instructions: Instructions, Methods: spec.Methods, Deadline: spec.Deadline,
		Started: spec.Started, Sent: spec.Sent})
	var unsupported *NoOneOffError
	var notReady *AgentNotReadyError
	switch {
	case errors.Is(err, ErrOneOffBusy):
		return wake.Result{}, wake.ErrBusy
	case errors.Is(err, ErrOff):
		return wake.Result{}, wake.ErrOff
	case errors.As(err, &unsupported):
		return wake.Result{}, &wake.UnsupportedError{Agent: unsupported.Agent, Err: err}
	case errors.As(err, &notReady):
		return wake.Result{}, &wake.SignedOutError{Agent: notReady.Agent.Name, Err: err}
	case err != nil:
		return wake.Result{}, err
	}
	return wake.Result{Agent: res.Agent, Ended: string(res.Ended), Error: res.Error, Reply: res.Reply, Unsent: res.Unsent}, nil
}

// StopOneOffExec stops the one-off exec identity names; with "" it removes
// the member's Assistant containers.
func (r WakeRunner) StopOneOffExec(ctx context.Context, member domain.MemberID, identity string) error {
	err := r.S.StopOneOffExec(ctx, member, identity)
	if errors.Is(err, ErrOneOffBusy) {
		return wake.ErrBusy
	}
	return err
}

// AssistantAgent is the agent the member's Assistant runs, as a start
// would choose it.
func (r WakeRunner) AssistantAgent(ctx context.Context, member domain.MemberID) (string, error) {
	row, err := r.S.stored(ctx, member)
	if err != nil {
		return "", err
	}
	agents, err := r.S.agents(ctx, member)
	if err != nil {
		return "", err
	}
	agent, err := resolve(agents, "", row.Agent)
	var notReady *AgentNotReadyError
	if errors.As(err, &notReady) {
		return agent, nil
	}
	return agent, err
}

// AssistantSignedIn reports whether the member's Assistant has a sign-in
// for agent.
func (r WakeRunner) AssistantSignedIn(_ context.Context, member domain.MemberID, agent string) (bool, error) {
	return r.S.cfg.Host.AssistantLoginFound(member, agent)
}

// WakePack is a wake turn's prompt: the state pack of its batch, with what
// a carried session wrote as carried.Reads shows it to the member.
func WakePack(carried *carry.Service) func(context.Context, domain.MemberID, *store.WakeState) (string, error) {
	return func(ctx context.Context, member domain.MemberID, s *store.WakeState) (string, error) {
		readCarried(ctx, carried, member, s)
		return statePack(s, time.Now()).Text(), nil
	}
}
