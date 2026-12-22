package fallback

import (
	"fmt"
	"sync"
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

	mu sync.Mutex
	// asked: the usage of Model counts in this measure.
	asked bool
	// spent are the logins whose own limit of Model reads ExhaustedPercent
	// or more, whatever their owner's usage limit, and name what usage calls
	// that model.
	spent map[domain.Account]bool
	name  string
}

// NoModelUsageError refuses a launch whose model no login has usage left
// for. Model is its name in the usage read.
type NoModelUsageError struct{ Model string }

func (e *NoModelUsageError) Error() string {
	return fmt.Sprintf("No login has %s usage left; choose another model", e.Model)
}

// begin starts a measure, dropping what an earlier one of the launch read.
func (m *ModelLaunch) begin(harness string) error {
	m.asked, m.spent, m.name = false, map[domain.Account]bool{}, ""
	if m.Model == "" || harness != "claude" {
		return nil
	}
	payer, err := m.Payer()
	m.asked = err == nil && payer == ""
	return err
}

// withModel is a login's reading of its general windows, used where reported,
// or of Model's own where that is higher.
func (m *ModelLaunch) withModel(login domain.Account, provider quota.Provider, used float64, reported bool) (float64, bool) {
	if !m.asked {
		return used, reported
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for _, window := range provider.Windows {
		if !window.For(m.Model) {
			continue
		}
		own, _ := highestUsed(provider, []string{window.ID}, now)
		used, reported = max(used, own), true
		if own < ExhaustedPercent {
			continue
		}
		m.spent[login] = true
		if m.name == "" || window.Model < m.name {
			m.name = window.Model
		}
	}
	return used, reported
}
