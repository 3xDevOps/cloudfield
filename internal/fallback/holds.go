package fallback

import (
	"maps"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

type usageHold struct {
	ModelRefusal
	at time.Time
}

// The empty model is the login-wide hold for credits or unreadable usage.
var runOuts = struct {
	sync.Mutex
	holds map[runOut]map[string]usageHold
	using map[runOut]time.Time
}{
	holds: make(map[runOut]map[string]usageHold),
	using: make(map[runOut]time.Time),
}

func remember(key runOut, model string, refusal ModelRefusal, at time.Time) {
	runOuts.Lock()
	defer runOuts.Unlock()
	held := runOuts.holds[key]
	if held == nil {
		held = make(map[string]usageHold)
		runOuts.holds[key] = held
	}
	if prior := held[model]; prior.at.After(at) || prior.KnownReset && prior.Until.After(at) && !refusal.KnownReset {
		return
	}
	held[model] = usageHold{refusal, at}
	if model == "" {
		delete(runOuts.using, key)
	}
}

// activeHoldsLocked is the single expiry check for routing and display.
// A cached answer from before the refusal cannot release it. A later
// reading must actually report room in a window relevant to this model.
func activeHoldsLocked(key runOut, now time.Time, reading *quota.Provider) map[string]usageHold {
	held := runOuts.holds[key]
	maps.DeleteFunc(held, func(model string, h usageHold) bool {
		if !h.Until.After(now) {
			return true
		}
		if reading == nil || reading.Status != "ok" || !reading.CheckedAt.After(h.at) {
			return false
		}
		used, reported := highestUsed(*reading, windows[key.agent], now)
		if used >= ExhaustedPercent {
			return false
		}
		if model == "" {
			for _, w := range reading.Windows {
				if Spent(w, key.agent, domain.NoUsageLimit, now) {
					return false
				}
			}
			return reported
		}
		own := quota.ModelWindows(reading.Windows, model, now)
		for _, w := range own {
			if w.UsedPercent >= ExhaustedPercent {
				return false
			}
		}
		return len(own) != 0 || reported && !h.KnownReset
	})
	if len(held) == 0 {
		delete(runOuts.holds, key)
	}
	return held
}

// NoteRunOut records a login-wide refusal for an unreadable or credit balance.
func NoteRunOut(account domain.Account, agent string, at time.Time) {
	remember(runOut{account, agent}, "", ModelRefusal{Until: at.Add(runOutFor)}, at)
}

func ranOutRecently(account domain.Account, agent string, now time.Time) bool {
	runOuts.Lock()
	defer runOuts.Unlock()
	_, ok := activeHoldsLocked(runOut{account, agent}, now, nil)[""]
	return ok
}

// ModelRefusals returns a snapshot of the active per-model refusals.
func ModelRefusals(account domain.Account) map[string]ModelRefusal {
	return modelRefusals(account, time.Now())
}

func modelRefusals(account domain.Account, now time.Time) map[string]ModelRefusal {
	runOuts.Lock()
	defer runOuts.Unlock()
	var out map[string]ModelRefusal
	for model, hold := range activeHoldsLocked(runOut{account, "claude"}, now, nil) {
		if model != "" {
			if out == nil {
				out = make(map[string]ModelRefusal)
			}
			out[model] = hold.ModelRefusal
		}
	}
	return out
}

// ForgetLoginRunOuts invalidates a login's holds when its sign-in,
// available credit or routing settings change.
func ForgetLoginRunOuts(account domain.Account, agent string) {
	runOuts.Lock()
	defer runOuts.Unlock()
	key := runOut{account, agent}
	delete(runOuts.holds, key)
	delete(runOuts.using, key)
}

// ForgetRunOuts releases a member's logins after a removal.
func ForgetRunOuts(member domain.MemberID, agent string) {
	runOuts.Lock()
	defer runOuts.Unlock()
	maps.DeleteFunc(runOuts.holds, func(k runOut, _ map[string]usageHold) bool {
		return k.account.Member == member && k.agent == agent
	})
}
