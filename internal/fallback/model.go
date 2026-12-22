package fallback

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// ModelLaunch measures and selects for one launch that may ask for a model.
// A login that refused the model is exhausted. Otherwise its reading is
// the highest of its general windows and the model's own.
type ModelLaunch struct {
	// Model is the model asked for, as the launch names it.
	Model string
	// Payer names what signs the agent in whatever the login, empty when
	// nothing does. Where something does, no login's usage limits a model.
	Payer func() (string, error)
	// UsageUnknown checks the local billing kind, independently of the
	// usage response. Per-use and unidentified logins come last.
	UsageUnknown func(context.Context, domain.MemberID, domain.Account, string) (bool, error)

	// asked: the usage of Model counts in this measure.
	asked bool
	// spent names the model the requested login refused or exhausted.
	spent string
}

// NoModelUsageError refuses a launch whose model no login has usage left
// for. Model is its name in the usage read or the launch.
type NoModelUsageError struct{ Model string }

func (e *NoModelUsageError) Error() string {
	return fmt.Sprintf("No login has %s usage left; choose another model", e.Model)
}

// begin starts a measure, dropping what an earlier one of the launch read.
func (m *ModelLaunch) begin(harness string) error {
	m.asked, m.spent = false, ""
	if m.Model == "" || harness != "claude" {
		return nil
	}
	payer, err := m.Payer()
	m.asked = err == nil && payer == ""
	return err
}

// usedPercent reports the highest used share of account's quota windows in
// force for harness, the model's own included. spent is what usage calls the
// model where its own limit reads ExhaustedPercent or more. ok is false when
// that usage cannot be read: an agent without readable quota, a missing or
// API-key login, a failed or stale read, or a row reporting none of those
// windows.
func (m *ModelLaunch) usedPercent(ctx context.Context, usage QuotaReader, account domain.Account, harness string) (used float64, spent string, ok bool) {
	ids := windows[harness]
	if ids == nil {
		return 0, "", false
	}
	provider, ok := readUsage(ctx, usage, account, harness)
	if !ok {
		return 0, "", false
	}
	now := time.Now()
	used, ok = highestUsed(provider, ids, now)
	if !m.asked {
		return used, "", ok
	}
	for _, own := range quota.ModelWindows(provider.Windows, m.Model, now) {
		used, ok = max(used, own.UsedPercent), true
		if own.UsedPercent >= ExhaustedPercent {
			spent = own.Model
		}
	}
	return used, spent, ok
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
	runOuts.Lock()
	defer runOuts.Unlock()
	if runOuts.claude[account] == nil {
		runOuts.claude[account] = make(map[string]ModelRefusal)
	}
	if prior := runOuts.claude[account][model]; prior.KnownReset && prior.Until.After(at) && !refusal.KnownReset {
		return
	}
	runOuts.claude[account][model] = refusal
}

// ForgetModelRefusals releases a subscription when its owner enables credits.
func ForgetModelRefusals(account domain.Account) {
	runOuts.Lock()
	defer runOuts.Unlock()
	delete(runOuts.claude, account)
}

// ForgetLoginRunOuts clears the replaced login without releasing its siblings.
func ForgetLoginRunOuts(account domain.Account, agent string) {
	runOuts.Lock()
	defer runOuts.Unlock()
	if agent == "claude" {
		delete(runOuts.claude, account)
	}
	delete(runOuts.at, runOut{account, agent})
	delete(runOuts.using, runOut{account, agent})
}

// ModelRefusals returns the active refusals on a Claude login, by the
// model each session asked for.
func ModelRefusals(account domain.Account) map[string]ModelRefusal {
	return modelRefusals(account, time.Now())
}

func modelRefusals(account domain.Account, now time.Time) map[string]ModelRefusal {
	runOuts.Lock()
	defer runOuts.Unlock()
	held := runOuts.claude[account]
	maps.DeleteFunc(held, func(_ string, r ModelRefusal) bool { return !r.Until.After(now) })
	if len(held) == 0 {
		delete(runOuts.claude, account)
		return nil
	}
	return maps.Clone(held)
}

func (m *ModelLaunch) refused(account domain.Account, now time.Time) bool {
	if !m.asked {
		return false
	}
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
