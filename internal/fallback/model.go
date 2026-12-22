package fallback

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// PerUse is the Measured value of a candidate billed per use, for a launch
// that asks for a model with a limit of its own: it serves every model.
const PerUse = -3

// ModelLaunch measures and selects for one launch that may ask for a model.
// Where usage holds a limit of that model's own, a login's reading is the
// highest of its general windows and the model's, a login billed per use
// keeps its place in the order, and a launch no login can serve is refused.
// Otherwise, and where Model is empty, it chooses as Measure, MeasureStart
// and Select do.
type ModelLaunch struct {
	// Model is the model asked for, as the launch names it.
	Model string
	// PerUse reports whether a login is billed per use.
	PerUse func(ctx context.Context, login domain.Account) (bool, error)
	// Payer names what signs the agent in whatever the login, empty when
	// nothing does. Where something does, no login's usage limits a model.
	Payer func() (string, error)

	mu sync.Mutex
	// asked: the usage of Model counts in this measure.
	asked bool
	// limited: Model has a limit of its own, by its name or in a usage read.
	limited bool
	// spent are the logins whose own limit of Model reads ExhaustedPercent
	// or more, whatever their owner's usage limit.
	spent map[domain.Account]bool
}

// NoModelUsageError refuses a launch whose model no login has usage left for.
type NoModelUsageError struct{ Model string }

func (e *NoModelUsageError) Error() string {
	return fmt.Sprintf("No login has %s usage left; choose another model", e.Model)
}

// begin starts a measure, dropping what an earlier one of the launch read.
func (m *ModelLaunch) begin(harness string) error {
	m.asked, m.limited, m.spent = false, false, map[domain.Account]bool{}
	if m.Model == "" || harness != "claude" {
		return nil
	}
	payer, err := m.Payer()
	if err != nil {
		return err
	}
	m.asked = payer == ""
	m.limited = m.asked && quota.HasModelWindow(harness, m.Model)
	return nil
}

// unread is the value of a login whose usage cannot be read.
func (m *ModelLaunch) unread(ctx context.Context, login domain.Account) float64 {
	if m.asked {
		if perUse, err := m.PerUse(ctx, login); err == nil && perUse {
			return PerUse
		}
	}
	return Unknown
}

// settlePerUse counts logins billed per use as Unknown, as for a launch that
// asks for no model, once no usage read holds a limit of Model's own.
func (m *ModelLaunch) settlePerUse(measured Measured) {
	if m.limited {
		return
	}
	for login, used := range measured {
		if used == PerUse {
			measured[login] = Unknown
		}
	}
}

// withModel is a login's reading of its general windows, used where reported,
// or of Model's own where that is higher.
func (m *ModelLaunch) withModel(login domain.Account, provider quota.Provider, used float64, reported bool) (float64, bool) {
	if !m.asked {
		return used, reported
	}
	var ids []string
	for _, window := range provider.Windows {
		if window.For(m.Model) {
			ids = append(ids, window.ID)
		}
	}
	own, limited := highestUsed(provider, ids, time.Now())
	if !limited {
		return used, reported
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.limited = true
	m.spent[login] = own >= ExhaustedPercent
	return max(used, own), true
}
