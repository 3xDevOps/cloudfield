// Package fallback checks login ownership and provider usage. A usage
// reading never authorizes another login, even one owned by the same member.
package fallback

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ExhaustedPercent is the used share of a quota window at which an account
// counts as exhausted: at 95% one long agent turn can spend the rest within
// minutes.
const ExhaustedPercent = 95

// ReadTimeout bounds how long a launch waits on one account's quota read. A
// slower read counts as unreadable; it carries on and fills the quota cache
// for the next launch.
const ReadTimeout = 3 * time.Second

// QuotaReader reads the vendor quota of a member's default login without
// exposing its credentials or the provider's responses to the caller.
type QuotaReader interface {
	Read(ctx context.Context, account domain.MemberID, refresh bool) ([]quota.Provider, error)
}

// LoginReader is a QuotaReader that also reads the quota of a member's
// added login. Without it, an added login's usage is unreadable.
type LoginReader interface {
	ReadLogin(ctx context.Context, account domain.Account, refresh bool) ([]quota.Provider, error)
}

// windows are the quota windows a run of each agent draws on, keyed by agent
// and quota provider, which share a name. A model's own window counts only
// for a ModelLaunch that asks for that model.
var windows = map[string][]string{
	"claude": {"five_hour", "seven_day"},
	"codex":  {"primary", "secondary"},
}

// Reads reports whether Cloudfield reads harness's usage, and so can move its
// runs to another account.
func Reads(harness string) bool {
	return windows[harness] != nil
}

func Policy(order []string, _ bool) (domain.AccountFallback, error) {
	if len(order) > 0 {
		return domain.AccountFallback{}, errors.New("choose a single login for this session")
	}
	return domain.AccountFallback{Disabled: true}, nil
}

// ResolveLaunchAccount checks the request before looking up the login or
// reading quota. A stale client must not get information about another user.
func ResolveLaunchAccount(_ context.Context, _ store.Store, actor domain.MemberID, requested string) (domain.MemberID, error) {
	if actor == "" || requested != "" && requested != string(actor) {
		return "", fmt.Errorf("%w: use your own agent login", permissions.ErrDenied)
	}
	return actor, nil
}

func ResolveLaunchAccountIn(ctx context.Context, st store.Store, actor domain.MemberID, requested string, _ []domain.WorkspaceID) (domain.MemberID, error) {
	return ResolveLaunchAccount(ctx, st, actor, requested)
}

// Usage reports the current login's highest active general usage window.
func Usage(ctx context.Context, usage QuotaReader, login domain.Account, harness string) (float64, bool) {
	provider, ok := readUsage(ctx, usage, login, harness)
	if !ok {
		return 0, false
	}
	return highestUsed(provider, windows[harness], time.Now())
}

// ClaudePlanLimit returns the last of the exhausted general windows to
// reset, as New session does. An unknown reset takes precedence.
func ClaudePlanLimit(ctx context.Context, usage QuotaReader, login domain.Account) *quota.Window {
	cache, ok := usage.(interface {
		CachedClaudeWindows(context.Context, domain.Account) []quota.Window
	})
	if !ok {
		return nil
	}
	read := cache.CachedClaudeWindows(ctx, login)
	now := time.Now()
	var last *quota.Window
	for _, w := range read {
		if !slices.Contains(windows["claude"], w.ID) || w.UsedPercent < ExhaustedPercent || w.ResetsAt != nil && !w.ResetsAt.After(now) {
			continue
		}
		if last == nil || last.ResetsAt != nil && (w.ResetsAt == nil || w.ResetsAt.After(*last.ResetsAt)) {
			last = &w
		}
	}
	return last
}

// readUsage reads account's current quota for harness, waiting at most
// ReadTimeout.
func readUsage(ctx context.Context, usage QuotaReader, account domain.Account, harness string) (quota.Provider, bool) {
	if usage == nil || !Reads(harness) {
		return quota.Provider{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, ReadTimeout)
	defer cancel()
	var (
		providers []quota.Provider
		err       error
	)
	if account.Login.Added() {
		logins, ok := usage.(LoginReader)
		if !ok {
			return quota.Provider{}, false
		}
		providers, err = logins.ReadLogin(ctx, account, false)
	} else {
		providers, err = usage.Read(ctx, account.Member, false)
	}
	if err != nil {
		return quota.Provider{}, false
	}
	NoteUsage(account, providers)
	i := slices.IndexFunc(providers, func(p quota.Provider) bool { return p.Provider == harness })
	if i < 0 || providers[i].Status != "ok" {
		return quota.Provider{}, false
	}
	return providers[i], true
}

// highestUsed is the highest used share of provider's windows ids that have
// not reset; reported is false when it holds none of them.
func highestUsed(provider quota.Provider, ids []string, now time.Time) (used float64, reported bool) {
	for _, window := range provider.Windows {
		if !slices.Contains(ids, window.ID) {
			continue
		}
		reported = true
		if window.ResetsAt == nil || window.ResetsAt.After(now) {
			used = max(used, window.UsedPercent)
		}
	}
	return used, reported
}

const runOutFor = 30 * time.Minute

type runOut struct {
	account domain.Account
	agent   string
}

func ResolveRunLogin(ctx context.Context, st store.Store, actor domain.MemberID, run *domain.Run, workspaces []domain.WorkspaceID) error {
	return ResolveLoginUse(ctx, st, actor, run.Account(), run.Harness, workspaces)
}

func ResolveLoginUse(ctx context.Context, st store.Store, actor domain.MemberID, login domain.Account, _ string, _ []domain.WorkspaceID) error {
	_, err := ResolveLaunchAccount(ctx, st, actor, string(login.Member))
	return err
}

// ResolveRunResume never switches logins on its own. A missing named
// login can only be replaced by an explicit choice of the same member.
func ResolveRunResume(ctx context.Context, st store.Store, actor domain.MemberID, run *domain.Run, workspaces []domain.WorkspaceID, chosen *domain.Account) (domain.Account, error) {
	if run.Harness == "codex" && (run.AccountLogin.Added() || chosen != nil && chosen.Login.Added()) {
		if chosen != nil {
			return run.Account(), fmt.Errorf("%w: select a named Codex login only on a new session", permissions.ErrDenied)
		}
		return run.Account(), resumeLoginUse(ctx, st, actor, run, run.Account(), workspaces)
	}
	if chosen != nil {
		return *chosen, resumeLoginUse(ctx, st, actor, run, *chosen, workspaces)
	}
	recorded := run.Account()
	err := resumeLoginUse(ctx, st, actor, run, recorded, workspaces)
	if !errors.Is(err, permissions.ErrDenied) && !errors.Is(err, store.ErrNotFound) {
		return recorded, err
	}
	if actor != run.HomeMember() {
		return recorded, err
	}
	logins, listErr := st.ListAgentLogins(ctx, actor, run.Harness)
	if listErr != nil {
		return recorded, errors.Join(err, listErr)
	}
	var usable []string
	for _, login := range logins {
		if login.ID.Added() && login.ID != recorded.Login && run.Harness != "codex" {
			usable = append(usable, fmt.Sprintf("%s/%s (%s)", actor, login.ID, login.Name))
		}
	}
	if recorded.Login.Added() || recorded.Member != actor {
		usable = append(usable, string(actor))
	}
	if len(usable) == 0 {
		return recorded, err
	}
	return recorded, fmt.Errorf("%w; resume the session on another login: %s", err, strings.Join(usable, ", "))
}

// resumeLoginUse refuses account as the login a sandbox built for actor's
// resume of run mounts.
func resumeLoginUse(ctx context.Context, st store.Store, actor domain.MemberID, run *domain.Run, account domain.Account, workspaces []domain.WorkspaceID) error {
	if err := ResolveLoginUse(ctx, st, actor, account, run.Harness, workspaces); err != nil {
		return err
	}
	if actor != run.HomeMember() || actor != account.Member {
		return fmt.Errorf("%w: resume only in your own environment", permissions.ErrDenied)
	}
	if !account.Login.Added() {
		return nil
	}
	logins, err := st.ListAgentLogins(ctx, account.Member, run.Harness)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(logins, func(l domain.AgentLogin) bool { return l.ID == account.Login }) {
		return fmt.Errorf("%w: login %s of this account was removed", permissions.ErrDenied, account.Login)
	}
	return nil
}
