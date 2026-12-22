package fallback

import (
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

// NoteUsage ends a report of credits in use on account's login that is older
// than a usage read of it, among providers, with no window at its limit.
func NoteUsage(account domain.Account, providers []quota.Provider) {
	now := time.Now()
	for _, provider := range providers {
		// A per-model window at its limit spends credits too.
		spent := slices.ContainsFunc(provider.Windows, func(w quota.Window) bool {
			return w.UsedPercent >= ExhaustedPercent && (w.ResetsAt == nil || w.ResetsAt.After(now))
		})
		if provider.Status != "ok" || len(provider.Windows) == 0 || spent {
			continue
		}
		key := runOut{account, provider.Provider}
		runOuts.Lock()
		if provider.CheckedAt.After(runOuts.using[key]) {
			delete(runOuts.using, key)
		}
		runOuts.Unlock()
	}
}

// CachedReader is a QuotaReader that also gives the last usage it read of a
// login, however old, without asking the vendor; its status is not ok once
// a later read failed.
type CachedReader interface {
	Cached(account domain.Account) []quota.Provider
}

// ReadCredits reports the credits of account's login of agent, RefusedUntil
// only where its owner lets sessions spend them and the login is passed
// over: not where usage read since the refusal shows it below its limit, a
// model's own included, as a launch that asks for that model goes by it,
// unless a later read failed, as a choice then goes by the refusal. It never
// waits on the vendor.
func ReadCredits(usage QuotaReader, account domain.Account, agent string, spends bool) Credits {
	var providers []quota.Provider
	if cached, ok := usage.(CachedReader); ok {
		providers = cached.Cached(account)
		NoteUsage(account, providers)
	}
	now := time.Now()
	key := runOut{account, agent}
	runOuts.Lock()
	defer runOuts.Unlock()
	c := Credits{UsingAt: runOuts.using[key]}
	at, refused := runOuts.at[key]
	below := slices.ContainsFunc(providers, func(p quota.Provider) bool {
		_, reported := highestUsed(p, windows[agent], now)
		spent := slices.ContainsFunc(p.Windows, func(w quota.Window) bool { return Spent(w, agent, domain.NoUsageLimit, now) })
		return p.Provider == agent && p.Status == "ok" && reported && !spent && p.CheckedAt.After(at)
	})
	if refused && spends && !below && now.Sub(at) < runOutFor {
		c.RefusedUntil = at.Add(runOutFor)
	}
	return c
}
