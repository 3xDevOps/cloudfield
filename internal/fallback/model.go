package fallback

import (
	"context"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// ModelLaunch measures and selects for one launch that may ask for a model.
// Where a login's usage holds a limit of that model's own, its reading is
// the highest of its general windows and the model's, and a launch no login
// can serve is refused. Otherwise, and where Model is empty, it chooses as
// Measure, MeasureStart and Select do.
type ModelLaunch struct {
	// Model is the model asked for, as the launch names it.
	Model string
	// Payer names what signs the agent in whatever the login, empty when
	// nothing does. Where something does, no login's usage limits a model.
	Payer func() (string, error)

	// asked: the usage of Model counts in this measure.
	asked bool
	// spent is what usage calls Model where the requested login's own limit
	// of it reads ExhaustedPercent or more, whatever its owner's usage limit.
	spent string
}

// NoModelUsageError refuses a launch whose model no login has usage left
// for. Model is its name in the usage read.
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
