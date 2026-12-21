package fallback

import (
	"context"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// Credits is what a login's sessions reported of its account's usage
// credits; a zero time where nothing stands.
type Credits struct {
	// RefusedUntil is when a login that ran out at its plan limit stops
	// being passed over.
	RefusedUntil time.Time
	// UsingAt is when a session last reported spending them.
	UsingAt time.Time
}

// NoteCredits records whether a session on account's login of agent
// reported at that it spends the account's usage credits.
func NoteCredits(account domain.Account, agent string, using bool, at time.Time) {
	runOuts.Lock()
	defer runOuts.Unlock()
	if using {
		runOuts.using[runOut{account, agent}] = at
	} else {
		delete(runOuts.using, runOut{account, agent})
	}
}

// ReadCredits reports the credits of account's login of agent, RefusedUntil
// only where its owner lets sessions spend them. It reads the login's usage
// only when a session reported something: below its limit a login is not
// passed over, and spends plan usage again.
func ReadCredits(ctx context.Context, usage QuotaReader, account domain.Account, agent string, spends bool) Credits {
	now := time.Now()
	key := runOut{account, agent}
	var c Credits
	runOuts.Lock()
	if at, ok := runOuts.at[key]; ok && spends && now.Sub(at) < runOutFor {
		c.RefusedUntil = at.Add(runOutFor)
	}
	c.UsingAt = runOuts.using[key]
	runOuts.Unlock()
	if usage == nil || c == (Credits{}) {
		return c
	}
	provider, ok := readUsage(ctx, usage, account, agent)
	if !ok {
		return c
	}
	if used, reported := highestUsed(provider, windows[agent], now); reported && used < ExhaustedPercent {
		c.RefusedUntil = time.Time{}
	}
	// A per-model window at its limit spends credits too.
	spent := slices.ContainsFunc(provider.Windows, func(w quota.Window) bool {
		return w.UsedPercent >= ExhaustedPercent && (w.ResetsAt == nil || w.ResetsAt.After(now))
	})
	if len(provider.Windows) > 0 && !spent && provider.CheckedAt.After(c.UsingAt) {
		c.UsingAt = time.Time{}
	}
	return c
}
