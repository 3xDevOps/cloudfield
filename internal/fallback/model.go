package fallback

import (
	"context"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
)

// ModelLaunch checks the requested model on the selected login only.
type ModelLaunch struct {
	Model string
	Payer func() (string, error)
}

type NoModelUsageError struct{ Model string }

func (e *NoModelUsageError) Error() string {
	return fmt.Sprintf("This login has no %s usage left; choose another model", e.Model)
}

func (m *ModelLaunch) Check(ctx context.Context, usage QuotaReader, launcher domain.MemberID, login domain.Account, harness string) error {
	owner, err := ResolveLaunchAccount(ctx, nil, launcher, string(login.Member))
	if err != nil || harness != "claude" || m.Model == "" {
		return err
	}
	if m.Payer != nil {
		if payer, err := m.Payer(); err != nil || payer != "" {
			return err
		}
	}
	login.Member = owner
	if provider, ok := readUsage(ctx, usage, login, harness); ok {
		for _, window := range quota.ModelWindows(provider.Windows, m.Model, time.Now()) {
			if window.UsedPercent >= ExhaustedPercent {
				return &NoModelUsageError{Model: window.Model}
			}
		}
	}
	if m.refused(login, time.Now()) {
		return &NoModelUsageError{Model: m.Model}
	}
	return nil
}

// ModelRefusal holds a login back until a matching reset or a timeout.
type ModelRefusal struct {
	Until      time.Time
	KnownReset bool
}

// NoteModelRunOut remembers a refusal from the login owner's Claude session.
// Only a spent window for the model can supply a reset. A general reading
// says nothing about whether Claude will accept the model again.
func NoteModelRunOut(account domain.Account, model string, providers []quota.Provider, at time.Time) {
	var until time.Time
	var generalSpent, modelSpent bool
	for _, p := range providers {
		if p.Provider != "claude" || p.Status != "ok" {
			continue
		}
		general, _ := highestUsed(p, windows["claude"], at)
		generalSpent = generalSpent || general >= ExhaustedPercent
		for _, w := range quota.ModelWindows(p.Windows, model, at) {
			if w.UsedPercent < ExhaustedPercent {
				continue
			}
			modelSpent = true
			if w.ResetsAt != nil && w.ResetsAt.After(until) {
				until = *w.ResetsAt
			}
		}
	}
	// General limits already govern every model and can reset sooner.
	if generalSpent && !modelSpent {
		return
	}
	refusal := ModelRefusal{Until: until, KnownReset: !until.IsZero()}
	if !refusal.KnownReset {
		refusal.Until = at.Add(runOutFor)
	}
	remember(runOut{account, "claude"}, model, refusal, at)
}

func (m *ModelLaunch) refused(account domain.Account, now time.Time) bool {
	held := modelRefusals(account, now)
	if _, ok := held[m.Model]; ok {
		return true
	}
	var models []quota.Window
	for model := range held {
		models = append(models, quota.Window{Model: model})
	}
	return len(models) > 0 && len(quota.ModelWindows(models, m.Model, now)) > 0
}
