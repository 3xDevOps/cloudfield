package fallback

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/quota"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// usageByLogin answers each login's Claude quota; a login without an entry
// has no readable usage, as a Console login has none.
type usageByLogin map[domain.Account]float64

func (u usageByLogin) Read(ctx context.Context, account domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(account), refresh)
}

func (u usageByLogin) ReadLogin(_ context.Context, account domain.Account, _ bool) ([]quota.Provider, error) {
	used, ok := u[account]
	if !ok {
		return []quota.Provider{{Provider: "claude", Status: "unsupported"}}, nil
	}
	resets := time.Now().Add(time.Hour)
	return []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{{ID: "five_hour", UsedPercent: used, ResetsAt: &resets}}}}, nil
}

type loginWorld struct {
	db     *store.DB
	ids    map[string]domain.MemberID
	logins map[string]domain.Account
	ws     domain.WorkspaceID
}

// newLoginWorld has Lena, and Ada and Bo who share their accounts with her.
// Each named login "<member>/<name>" is added in the order given; the
// member's default login is "<member>/default".
func newLoginWorld(t *testing.T, added ...string) *loginWorld {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "fallback.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w := &loginWorld{db: db, ids: map[string]domain.MemberID{}, logins: map[string]domain.Account{}}
	ws := &domain.Workspace{Name: "app"}
	if err := db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	w.ws = ws.ID
	for _, name := range []string{"Lena", "Ada", "Bo"} {
		m := &domain.Member{DisplayName: name, TailnetLogin: strings.ToLower(name) + "@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		if err := db.GrantWorkspace(ctx, ws.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
		w.ids[name] = m.ID
		w.logins[name+"/default"] = domain.AccountOf(m.ID)
	}
	for _, owner := range []string{"Ada", "Bo"} {
		if _, err := db.ShareAccount(ctx, w.ids[owner], w.ids["Lena"]); err != nil {
			t.Fatal(err)
		}
	}
	for i, spec := range added {
		member, name, _ := strings.Cut(spec, "/")
		id := domain.LoginID("lgn-" + strings.Repeat("0", 9) + string(rune('a'+i)))
		if _, err := db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: w.ids[member], Agent: "claude", ID: id, Name: name, Shared: true, CreatedAt: time.Now()}, ""); err != nil {
			t.Fatal(err)
		}
		w.logins[spec] = domain.Account{Member: w.ids[member], Login: id}
	}
	return w
}

func (w *loginWorld) name(a domain.Account) string {
	for name, l := range w.logins {
		if l == a {
			return name
		}
	}
	return a.String()
}

// choose measures and selects for Lena's launch on requested.
func (w *loginWorld) choose(t *testing.T, requested string, usage map[string]float64, launchable Launchable) string {
	t.Helper()
	ctx := context.Background()
	reader := usageByLogin{}
	for name, used := range usage {
		reader[w.logins[name]] = used
	}
	launcher := w.ids["Lena"]
	measured, err := Measure(ctx, w.db, reader, launcher, w.logins[requested], "claude", domain.AccountFallback{})
	if err != nil {
		t.Fatal(err)
	}
	got, excluded := Select(ctx, w.db, measured, launcher, w.logins[requested], "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, launchable)
	if excluded != nil {
		t.Fatalf("excluded: %v", excluded)
	}
	return w.name(got)
}

// A spent login moves a launch to the account's next login in its owner's
// order, then to the launcher's own logins, before a teammate's account;
// and a login with unreadable usage is taken only when no readable one is
// left.
func TestSelectTriesTheAccountsLoginsThenTheLaunchersOwn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		added     []string
		requested string
		usage     map[string]float64
		want      string
	}{
		{"the account's next login", []string{"Lena/work", "Lena/spare"}, "Lena/default",
			map[string]float64{"Lena/default": 97, "Lena/work": 99, "Lena/spare": 40, "Ada/default": 0}, "Lena/spare"},
		{"own logins before a teammate's", []string{"Lena/work"}, "Ada/default",
			map[string]float64{"Ada/default": 97, "Lena/default": 80, "Lena/work": 30, "Bo/default": 0}, "Lena/default"},
		{"another account by usage when the launcher added none", nil, "Ada/default",
			map[string]float64{"Ada/default": 97, "Lena/default": 80, "Bo/default": 10}, "Bo/default"},
		{"an account served by its first login below the threshold", []string{"Bo/work"}, "Ada/default",
			map[string]float64{"Ada/default": 97, "Lena/default": 60, "Bo/default": 99, "Bo/work": 20}, "Bo/work"},
		{"unreadable only when nothing readable is left", []string{"Lena/console", "Lena/work"}, "Lena/default",
			map[string]float64{"Lena/default": 97, "Lena/work": 98, "Ada/default": 30}, "Ada/default"},
		{"unreadable last of all", []string{"Lena/console", "Lena/work"}, "Lena/default",
			map[string]float64{"Lena/default": 97, "Lena/work": 98, "Ada/default": 99, "Bo/default": 99}, "Lena/console"},
		{"another account's unreadable default last of all", []string{"Lena/work"}, "Lena/default",
			map[string]float64{"Lena/default": 97, "Lena/work": 98, "Bo/default": 99}, "Ada/default"},
		{"no unreadable default when nobody added a login", nil, "Lena/default",
			map[string]float64{"Lena/default": 97, "Bo/default": 99}, "Lena/default"},
		{"a launch below the threshold stays", []string{"Lena/work"}, "Lena/default",
			map[string]float64{"Lena/default": 50, "Lena/work": 0}, "Lena/default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, tc.added...)
			if got := w.choose(t, tc.requested, tc.usage, nil); got != tc.want {
				t.Fatalf("chose %s; want %s", got, tc.want)
			}
		})
	}
}

// spendCredits turns usage credits on for the named logins.
func (w *loginWorld) spendCredits(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		login := w.logins[name]
		if err := w.db.SetAgentLoginUsageCredits(t.Context(), login.Member, "claude", cmp.Or(login.Login, domain.DefaultLogin), true); err != nil {
			t.Fatal(err)
		}
	}
}

// A login whose owner lets it spend usage credits keeps its place at its
// plan limit, until its owner's session reports it run out; among other
// accounts, ranked by usage, it comes after every one with plan usage left.
func TestALoginSpendingCreditsKeepsItsPlaceAtItsLimit(t *testing.T) {
	spent := map[string]float64{"Lena/default": 97, "Lena/work": 99, "Lena/spare": 40, "Ada/default": 0}
	for _, tc := range []struct {
		name      string
		added     []string
		credits   []string
		ranOut    []string
		requested string
		usage     map[string]float64
		want      string
	}{
		{"off", []string{"Lena/work", "Lena/spare"}, nil, nil, "Lena/default", spent, "Lena/spare"},
		{"on for the requested login", []string{"Lena/work", "Lena/spare"}, []string{"Lena/default"}, nil, "Lena/default", spent, "Lena/default"},
		{"on for a candidate", []string{"Lena/work", "Lena/spare"}, []string{"Lena/work"}, nil, "Lena/default", spent, "Lena/work"},
		{"on for a later candidate", []string{"Lena/spare", "Lena/work"}, []string{"Lena/work"}, nil, "Lena/default", spent, "Lena/spare"},
		{"the requested login run out", []string{"Lena/work", "Lena/spare"}, []string{"Lena/default"}, []string{"Lena/default"}, "Lena/default", spent, "Lena/spare"},
		{"a candidate run out", []string{"Lena/work", "Lena/spare"}, []string{"Lena/work"}, []string{"Lena/work"}, "Lena/default", spent, "Lena/spare"},
		{"run out, then back below the limit", []string{"Lena/work", "Lena/spare"}, []string{"Lena/work"}, []string{"Lena/work"}, "Lena/default",
			map[string]float64{"Lena/default": 97, "Lena/work": 60, "Lena/spare": 80}, "Lena/work"},
		{"another account after one with plan usage", []string{"Lena/work", "Ada/work"}, []string{"Ada/default"}, nil, "Lena/default",
			map[string]float64{"Lena/default": 97, "Lena/work": 97, "Ada/default": 97, "Ada/work": 99, "Bo/default": 94}, "Bo/default"},
		{"another account's later login with plan usage", []string{"Lena/work", "Ada/work"}, []string{"Ada/default"}, nil, "Lena/default",
			map[string]float64{"Lena/default": 97, "Lena/work": 97, "Ada/default": 97, "Ada/work": 90, "Bo/default": 94}, "Ada/work"},
		{"another account when no plan usage is left", []string{"Lena/work", "Ada/work"}, []string{"Ada/work"}, nil, "Lena/default",
			map[string]float64{"Lena/default": 97, "Lena/work": 97, "Ada/default": 97, "Ada/work": 99, "Bo/default": 96}, "Ada/work"},
		{"another account before one unreadable", []string{"Lena/work", "Ada/work"}, []string{"Ada/work"}, nil, "Lena/default",
			map[string]float64{"Lena/default": 97, "Lena/work": 97, "Ada/default": 97, "Ada/work": 99}, "Ada/work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, tc.added...)
			w.spendCredits(t, tc.credits...)
			for _, name := range tc.ranOut {
				login := w.logins[name]
				NoteRunOut(login, "claude", time.Now())
				t.Cleanup(func() { ForgetRunOuts(login.Member, "claude") })
			}
			if got := w.choose(t, tc.requested, tc.usage, nil); got != tc.want {
				t.Fatalf("chose %s; want %s", got, tc.want)
			}
		})
	}
}

// The usage is read before the authorization mutex is held, so Select checks
// again that a login measured on usage credits may still spend them: one
// turned off or run out meanwhile is exhausted.
func TestSelectChecksCreditsAgain(t *testing.T) {
	turnOff := func(t *testing.T, w *loginWorld, login domain.Account) {
		if err := w.db.SetAgentLoginUsageCredits(t.Context(), login.Member, "claude", cmp.Or(login.Login, domain.DefaultLogin), false); err != nil {
			t.Fatal(err)
		}
	}
	runOut := func(t *testing.T, _ *loginWorld, login domain.Account) {
		NoteRunOut(login, "claude", time.Now())
		t.Cleanup(func() { ForgetRunOuts(login.Member, "claude") })
	}
	for _, tc := range []struct {
		name, credits, want string
		meanwhile           func(*testing.T, *loginWorld, domain.Account)
	}{
		{"a candidate unchanged", "Lena/work", "Lena/work", func(*testing.T, *loginWorld, domain.Account) {}},
		{"a candidate turned off", "Lena/work", "Lena/spare", turnOff},
		{"a candidate run out", "Lena/work", "Lena/spare", runOut},
		{"the requested login unchanged", "Lena/default", "Lena/default", func(*testing.T, *loginWorld, domain.Account) {}},
		{"the requested login turned off", "Lena/default", "Lena/spare", turnOff},
		{"the requested login run out", "Lena/default", "Lena/spare", runOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work", "Lena/spare")
			w.spendCredits(t, tc.credits)
			lena, requested := w.ids["Lena"], w.logins["Lena/default"]
			usage := usageByLogin{requested: 100, w.logins["Lena/work"]: 100, w.logins["Lena/spare"]: 20}
			measured, err := Measure(t.Context(), w.db, usage, lena, requested, "claude", domain.AccountFallback{})
			if err != nil {
				t.Fatal(err)
			}
			tc.meanwhile(t, w, w.logins[tc.credits])
			got, excluded := Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
			if excluded != nil || w.name(got) != tc.want {
				t.Fatalf("chose %s, %v; want %s", w.name(got), excluded, tc.want)
			}
		})
	}
}

// Callers say from measured why a launch or a move stayed, so Select records
// there that a login it found off usage credits is exhausted.
func TestSelectRecordsCreditsGone(t *testing.T) {
	for _, credits := range []string{"Lena/default", "Lena/work"} {
		t.Run(credits, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work")
			w.spendCredits(t, credits)
			lena, requested, login := w.ids["Lena"], w.logins["Lena/default"], w.logins[credits]
			usage := usageByLogin{requested: 100, w.logins["Lena/work"]: 100, w.logins["Ada/default"]: 100, w.logins["Bo/default"]: 100}
			measured, err := Measure(t.Context(), w.db, usage, lena, requested, "claude", domain.AccountFallback{})
			if err != nil || measured[login] != OnCredits {
				t.Fatalf("measured %v, %v; want %s on credits", measured, err, credits)
			}
			if err := w.db.SetAgentLoginUsageCredits(t.Context(), lena, "claude", cmp.Or(login.Login, domain.DefaultLogin), false); err != nil {
				t.Fatal(err)
			}
			got, excluded := Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
			if excluded != nil || got != requested || measured[login] < ExhaustedPercent {
				t.Fatalf("chose %s, %v, with %s measured %v; want Lena/default, with it exhausted", w.name(got), excluded, credits, measured[login])
			}
		})
	}
}

// Usage credits open no login to a teammate that its owner keeps out of
// shares or automatic use.
func TestCreditsShareNothing(t *testing.T) {
	w := newLoginWorld(t, "Lena/work", "Ada/private", "Ada/manual")
	w.spendCredits(t, "Ada/private", "Ada/manual")
	ada := w.ids["Ada"]
	if err := w.db.SetAgentLoginShared(t.Context(), ada, "claude", w.logins["Ada/private"].Login, false); err != nil {
		t.Fatal(err)
	}
	if err := w.db.SetAgentLoginAutomatic(t.Context(), ada, "claude", w.logins["Ada/manual"].Login, false); err != nil {
		t.Fatal(err)
	}
	usage := map[string]float64{"Lena/default": 97, "Lena/work": 97, "Ada/default": 97, "Ada/private": 97, "Ada/manual": 97, "Bo/default": 97}
	if got := w.choose(t, "Lena/default", usage, nil); got != "Lena/default" {
		t.Fatalf("chose %s; want Lena kept on her own login", got)
	}
}

// A run whose agent reported its login's limit moves to a login that
// spends usage credits, and never back to one it used, whose credits its
// report says are gone. A fallback order puts such a login at its account's
// place.
func TestMeasureNextMovesToALoginSpendingCredits(t *testing.T) {
	w := newLoginWorld(t, "Lena/work", "Lena/spare")
	w.spendCredits(t, "Lena/default", "Lena/work", "Lena/spare")
	lena, from := w.ids["Lena"], w.logins["Lena/default"]
	next := func(used []domain.Account, usage map[string]float64, order ...string) string {
		t.Helper()
		reader := usageByLogin{}
		for name, share := range usage {
			reader[w.logins[name]] = share
		}
		var policy domain.AccountFallback
		for _, name := range order {
			policy.Order = append(policy.Order, w.ids[name])
		}
		measured, err := MeasureNext(t.Context(), w.db, reader, lena, from, used, "claude", policy)
		if err != nil {
			t.Fatal(err)
		}
		got, excluded := Select(t.Context(), w.db, measured, lena, from, "claude", []domain.WorkspaceID{w.ws}, policy, nil)
		if excluded != nil {
			t.Fatal(excluded)
		}
		return w.name(got)
	}
	usage := map[string]float64{"Lena/default": 97, "Lena/work": 97, "Lena/spare": 97, "Ada/default": 97, "Bo/default": 97}
	if got := next(nil, usage); got != "Lena/work" {
		t.Fatalf("moved to %s; want Lena/work", got)
	}
	if got := next([]domain.Account{w.logins["Lena/work"]}, usage); got != "Lena/spare" {
		t.Fatalf("moved to %s after using work; want Lena/spare", got)
	}
	used := []domain.Account{w.logins["Lena/work"], w.logins["Lena/spare"]}
	if got := next(used, usage); got != "Lena/default" {
		t.Fatalf("moved to %s after using every login; want none", got)
	}
	if _, err := w.db.AddAgentLogin(t.Context(), domain.AgentLogin{MemberID: w.ids["Ada"], Agent: "claude", ID: "lgn-ada0000000", Name: "work", Shared: true, CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	w.spendCredits(t, "Ada/default")
	usage["Bo/default"] = 10
	if got := next(used, usage, "Ada", "Bo"); got != "Ada/default" {
		t.Fatalf("moved to %s with the order Ada, Bo; want Ada/default", got)
	}
}

// A teammate is served by the owner's order and never by a login the owner
// turned automatic or use-for-shares off for; the owner's own launch still
// skips only the logins not automatic.
func TestSelectHonoursTheOwnersSwitches(t *testing.T) {
	w := newLoginWorld(t, "Ada/private", "Ada/manual", "Ada/open")
	ctx := context.Background()
	if err := w.db.SetAgentLoginShared(ctx, w.ids["Ada"], "claude", w.logins["Ada/private"].Login, false); err != nil {
		t.Fatal(err)
	}
	if err := w.db.SetAgentLoginAutomatic(ctx, w.ids["Ada"], "claude", w.logins["Ada/manual"].Login, false); err != nil {
		t.Fatal(err)
	}
	usage := map[string]float64{"Ada/default": 97, "Ada/private": 0, "Ada/manual": 0, "Ada/open": 50, "Lena/default": 99, "Bo/default": 99}
	if got := w.choose(t, "Ada/default", usage, nil); got != "Ada/open" {
		t.Fatalf("Lena's launch on Ada's spent default chose %s; want Ada/open", got)
	}
	reader := usageByLogin{}
	for name, used := range usage {
		reader[w.logins[name]] = used
	}
	measured, err := Measure(ctx, w.db, reader, w.ids["Ada"], w.logins["Ada/default"], "claude", domain.AccountFallback{})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := Select(ctx, w.db, measured, w.ids["Ada"], w.logins["Ada/default"], "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
	if w.name(got) != "Ada/private" {
		t.Fatalf("Ada's own launch chose %s; want Ada/private, her next automatic login", w.name(got))
	}
}

// A candidate the launch cannot run on, such as a login that cannot sign
// in, is passed over for the next one.
func TestSelectSkipsALoginLaunchableRefuses(t *testing.T) {
	w := newLoginWorld(t, "Lena/work", "Lena/spare")
	refuse := func(_ context.Context, a domain.Account) (bool, error) { return a != w.logins["Lena/work"], nil }
	got := w.choose(t, "Lena/default", map[string]float64{"Lena/default": 97, "Lena/work": 10, "Lena/spare": 20}, refuse)
	if got != "Lena/spare" {
		t.Fatalf("chose %s; want Lena/spare", got)
	}
}

// A member who holds a share of a run's account reaches the run only while
// its login is on for shares; its owner always does.
func TestResolveRunLoginNeedsTheLoginShared(t *testing.T) {
	w := newLoginWorld(t, "Ada/work")
	ctx := context.Background()
	run := &domain.Run{MemberID: w.ids["Lena"], AccountMemberID: w.ids["Ada"], AccountLogin: w.logins["Ada/work"].Login, Harness: "claude"}
	if err := ResolveRunLogin(ctx, w.db, w.ids["Lena"], run, nil); err != nil {
		t.Fatalf("Lena on Ada's shared login: %v", err)
	}
	if err := w.db.SetAgentLoginShared(ctx, w.ids["Ada"], "claude", run.AccountLogin, false); err != nil {
		t.Fatal(err)
	}
	if err := ResolveRunLogin(ctx, w.db, w.ids["Lena"], run, nil); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("Lena on Ada's unshared login: %v; want denied", err)
	}
	if err := ResolveRunLogin(ctx, w.db, w.ids["Ada"], run, nil); err != nil {
		t.Fatalf("Ada on her own login: %v", err)
	}
	if err := ResolveRunLogin(ctx, w.db, w.ids["Bo"], run, nil); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("Bo, who holds no share: %v; want denied", err)
	}
}

// Resuming a session on a login whose owner keeps login rows needs, for
// the member resuming it, the session's owner and the member whose home
// it mounts, the login on for shares and automatic unless they own it. An
// owner who keeps no rows has only the default login, which needs the
// share of the resuming member and of the member whose home it mounts.
func TestResolveRunResumeChecksEveryMemberAndBothSwitches(t *testing.T) {
	w := newLoginWorld(t, "Ada/work")
	ctx := context.Background()
	lena, ada, bo := w.ids["Lena"], w.ids["Ada"], w.ids["Bo"]
	onAdasDefault := &domain.Run{MemberID: lena, AccountMemberID: ada, Harness: "claude"}
	if _, err := ResolveRunResume(ctx, w.db, lena, onAdasDefault, nil, nil); err != nil {
		t.Fatalf("Lena reopening her session on Ada's default: %v", err)
	}
	if err := w.db.SetAgentLoginAutomatic(ctx, ada, "claude", domain.DefaultLogin, false); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRunResume(ctx, w.db, lena, onAdasDefault, nil, nil); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("Lena reopening on Ada's default, automatic off: %v; want denied", err)
	}
	if err := w.db.SetAgentLoginAutomatic(ctx, ada, "claude", domain.DefaultLogin, true); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.RevokeAccountShare(ctx, ada, lena); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRunResume(ctx, w.db, ada, onAdasDefault, nil, nil); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("Ada reopening Lena's session on her default after revoking Lena's share: %v; want denied", err)
	}
	onBosDefault := &domain.Run{MemberID: lena, AccountMemberID: bo, Harness: "claude"}
	if _, err := w.db.RevokeAccountShare(ctx, bo, lena); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRunResume(ctx, w.db, bo, onBosDefault, nil, nil); err != nil {
		t.Fatalf("Bo, who keeps no login rows, reopening Lena's session on his default: %v; want allowed, as before logins existed", err)
	}
}

// A session whose recorded login was removed, or turned off for it, is not
// lost: the refusal names the logins it may resume on, and a resume that
// names one of them is taken.
func TestResumeAcceptsAnotherLoginWhenTheRecordedOneIsGone(t *testing.T) {
	w := newLoginWorld(t, "Lena/work", "Lena/spare", "Ada/team")
	ctx := context.Background()
	lena, work, spare, team := w.ids["Lena"], w.logins["Lena/work"], w.logins["Lena/spare"], w.logins["Ada/team"]
	run := &domain.Run{MemberID: lena, HomeMemberID: lena, AccountMemberID: lena, AccountLogin: work.Login, Harness: "claude"}
	if got, err := ResolveRunResume(ctx, w.db, lena, run, []domain.WorkspaceID{w.ws}, nil); err != nil || got != work {
		t.Fatalf("resume on the recorded login = %s, %v; want it", got, err)
	}
	if err := w.db.DeleteAgentLogin(ctx, lena, "claude", work.Login); err != nil {
		t.Fatal(err)
	}
	if err := w.db.SetAgentLoginAutomatic(ctx, w.ids["Ada"], "claude", team.Login, false); err != nil {
		t.Fatal(err)
	}
	_, err := ResolveRunResume(ctx, w.db, lena, run, []domain.WorkspaceID{w.ws}, nil)
	if !errors.Is(err, permissions.ErrDenied) || !strings.Contains(err.Error(), "was removed") {
		t.Fatalf("resume on a removed login = %v; want denied, saying so", err)
	}
	listed := err.Error()[strings.Index(err.Error(), "another login: "):]
	for name, want := range map[string]bool{
		w.logins["Lena/default"].String(): true, spare.String() + " (spare)": true, w.logins["Ada/default"].String(): true,
		w.logins["Bo/default"].String(): true, team.String(): false, work.String(): false,
	} {
		if got := slices.Contains(strings.Split(strings.TrimPrefix(listed, "another login: "), ", "), name); got != want {
			t.Errorf("refusal %q lists %s: %v, want %v", err, name, got, want)
		}
	}
	if got, err := ResolveRunResume(ctx, w.db, lena, run, []domain.WorkspaceID{w.ws}, &spare); err != nil || got != spare {
		t.Fatalf("resume naming another of Lena's logins = %s, %v; want it taken", got, err)
	}
	if _, err := ResolveRunResume(ctx, w.db, lena, run, []domain.WorkspaceID{w.ws}, &team); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("resume naming a login with automatic off = %v; want denied", err)
	}
	if _, err := ResolveRunResume(ctx, w.db, lena, run, []domain.WorkspaceID{w.ws}, &work); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("resume naming the removed login = %v; want denied", err)
	}
}

// A teammate's resume of a session never builds on a default login the
// member whose home the sandbox mounts may not launch on, and the refusal
// never offers one.
func TestAResumeOnADefaultLoginNeedsTheHomeMembersShare(t *testing.T) {
	w := newLoginWorld(t)
	ctx := context.Background()
	lena, ada, lenas := w.ids["Lena"], w.ids["Ada"], w.logins["Lena/default"]
	adas := &domain.Run{MemberID: ada, HomeMemberID: ada, AccountMemberID: ada, Harness: "claude"}
	if _, err := w.db.RevokeAccountShare(ctx, ada, lena); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRunResume(ctx, w.db, lena, adas, nil, nil); !errors.Is(err, permissions.ErrDenied) || strings.Contains(err.Error(), "another login") {
		t.Fatalf("Lena resuming Ada's session on its recorded login = %v; want denied, offering no login Ada holds no share of", err)
	}
	if _, err := ResolveRunResume(ctx, w.db, lena, adas, nil, &lenas); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("Lena resuming Ada's session on her own default login = %v; want denied, as Lena never shared it with Ada", err)
	}
}

// A launch that named no login and starts on one billed per use takes the
// first candidate with readable usage left, in the same order, before it,
// and stays on it when none is left.
func TestAStartBilledPerUseIsTakenOnlyWhenNoReadableLoginIsLeft(t *testing.T) {
	for _, tc := range []struct {
		name      string
		added     []string
		requested string
		usage     map[string]float64
		want      string
	}{
		{"the account's next login", []string{"Lena/console", "Lena/work"}, "Lena/console",
			map[string]float64{"Lena/default": 99, "Lena/work": 40, "Ada/default": 0}, "Lena/work"},
		{"the launcher's own login before a teammate's", []string{"Ada/console", "Lena/work"}, "Ada/console",
			map[string]float64{"Ada/default": 97, "Lena/default": 99, "Lena/work": 30, "Bo/default": 0}, "Lena/work"},
		{"another account", []string{"Lena/console"}, "Lena/console",
			map[string]float64{"Lena/default": 97, "Ada/default": 60, "Bo/default": 20}, "Bo/default"},
		{"stays when nothing readable is left", []string{"Lena/console", "Lena/spare"}, "Lena/console",
			map[string]float64{"Lena/default": 97, "Ada/default": 99, "Bo/default": 99}, "Lena/console"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, tc.added...)
			ctx := context.Background()
			reader := usageByLogin{}
			for name, used := range tc.usage {
				reader[w.logins[name]] = used
			}
			launcher, requested := w.ids["Lena"], w.logins[tc.requested]
			measured, err := MeasureStart(ctx, w.db, reader, launcher, requested, "claude", domain.AccountFallback{}, true)
			if err != nil {
				t.Fatal(err)
			}
			got, excluded := Select(ctx, w.db, measured, launcher, requested, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
			if excluded != nil || w.name(got) != tc.want {
				t.Fatalf("chose %s, %v; want %s", w.name(got), excluded, tc.want)
			}
		})
	}
}

// A login whose owner's session ran out on it is passed over by launches of
// that agent only, and no longer once one of the member's logins of that
// agent is removed.
func TestARunOutIsPassedOverForItsAgentOnly(t *testing.T) {
	w := newLoginWorld(t, "Ada/console")
	ada, console := w.ids["Ada"], w.logins["Ada/console"]
	t.Cleanup(func() { ForgetRunOuts(ada, "claude") })
	measure := func(agent string) Measured {
		t.Helper()
		measured, err := Measure(context.Background(), w.db, usageByLogin{}, ada, console, agent, domain.AccountFallback{})
		if err != nil {
			t.Fatal(err)
		}
		return measured
	}
	NoteRunOut(console, "claude", time.Now())
	if got := measure("claude")[console]; got != 100 {
		t.Fatalf("claude's console login measured %v; want it passed over at 100", got)
	}
	if got, ok := measure("codex")[console]; ok {
		t.Fatalf("codex's console login measured %v; want Claude Code's run-out kept to Claude Code", got)
	}
	ForgetRunOuts(ada, "claude")
	if got, ok := measure("claude")[console]; ok {
		t.Fatalf("after a removal claude's console login measured %v; want the run-out forgotten", got)
	}
}

type defaultCodexUsage map[domain.MemberID]float64

func (u defaultCodexUsage) Read(_ context.Context, member domain.MemberID, _ bool) ([]quota.Provider, error) {
	used, ok := u[member]
	if !ok {
		return []quota.Provider{{Provider: "codex", Status: "unsupported"}}, nil
	}
	reset := time.Now().Add(time.Hour)
	return []quota.Provider{{Provider: "codex", Status: "ok", Windows: []quota.Window{{ID: "primary", UsedPercent: used, ResetsAt: &reset}}}}, nil
}

func TestNamedCodexLeavesDefaultFallbackUnchanged(t *testing.T) {
	w := newLoginWorld(t)
	ctx := t.Context()
	self, shared, spare := w.ids["Lena"], w.ids["Ada"], w.ids["Bo"]
	from := domain.AccountOf(shared)
	for _, added := range []bool{false, true} {
		if added {
			if _, err := w.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: self, ID: "lgn-work000000", Agent: "codex", Name: "work", CreatedAt: time.Now()}, ""); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct {
			order []domain.MemberID
			want  domain.MemberID
		}{
			{[]domain.MemberID{spare, self}, spare},
			{nil, spare},
			{[]domain.MemberID{self}, shared},
		} {
			usage := defaultCodexUsage{shared: 100, spare: 10, self: 80}
			if tc.want == shared {
				delete(usage, self)
			}
			policy := domain.AccountFallback{Order: tc.order}
			measured, err := Measure(ctx, w.db, usage, self, from, "codex", policy)
			if err != nil {
				t.Fatal(err)
			}
			got, excluded := Select(ctx, w.db, measured, self, from, "codex", []domain.WorkspaceID{w.ws}, policy, nil)
			if got != domain.AccountOf(tc.want) || excluded != nil {
				t.Errorf("added=%v order=%v chose %s, %v, want %s", added, tc.order, w.name(got), excluded, w.name(domain.AccountOf(tc.want)))
			}
			if _, ok := measured[domain.AccountOf(self)]; ok && tc.want == shared {
				t.Errorf("added=%v: included unreadable default as an alternate", added)
			}
		}
	}
}

func TestNamedCodexDefaultResumeAfterHandoff(t *testing.T) {
	w := newLoginWorld(t)
	ctx := t.Context()
	ada, bo := w.ids["Ada"], w.ids["Bo"]
	run := &domain.Run{MemberID: bo, HomeMemberID: ada, AccountMemberID: ada, Harness: "codex"}
	check := func() {
		t.Helper()
		workspaces := []domain.WorkspaceID{w.ws}
		if got, err := ResolveRunResume(ctx, w.db, ada, run, workspaces, nil); err != nil || got != run.Account() {
			t.Errorf("Ada resuming her default login: %v", err)
		}
		if _, err := ResolveRunResume(ctx, w.db, bo, run, workspaces, nil); !errors.Is(err, permissions.ErrDenied) {
			t.Errorf("Bo without a share: %v", err)
		}
	}
	check()
	if _, err := w.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: ada, ID: "lgn-work000000", Agent: "codex", Name: "work", CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	check()
	if err := w.db.SetAgentLoginShared(ctx, ada, "codex", domain.DefaultLogin, false); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRunResume(ctx, w.db, w.ids["Lena"], run, []domain.WorkspaceID{w.ws}, nil); !errors.Is(err, ErrOffForShares) {
		t.Error("default login sharing switch ignored")
	}
}

func TestNamedCodexResume(t *testing.T) {
	w := newLoginWorld(t)
	ctx := t.Context()
	member := w.ids["Ada"]
	login, err := w.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: member, ID: "lgn-work000000", Agent: "codex", Name: "work", CreatedAt: time.Now()}, "")
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{MemberID: member, AccountMemberID: member, HomeMemberID: member, AccountLogin: login.ID, Harness: "codex"}
	workspaces := []domain.WorkspaceID{w.ws}
	chosen := run.Account()
	if got, err := ResolveRunResume(ctx, w.db, member, run, workspaces, nil); err != nil || got != chosen {
		t.Fatal("did not retain named login")
	}
	if _, err := ResolveRunResume(ctx, w.db, w.ids["Lena"], run, workspaces, nil); err == nil {
		t.Fatal("shared account reached a named login")
	}
	def := domain.AccountOf(member)
	for _, target := range []domain.Account{chosen, def} {
		if _, err := ResolveRunResume(ctx, w.db, member, run, workspaces, &target); err == nil {
			t.Fatal("reselected on resume")
		}
	}
	if err := w.db.DeleteAgentLogin(ctx, member, "codex", login.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRunResume(ctx, w.db, member, run, workspaces, nil); err == nil {
		t.Fatal("missing login fell back")
	}
}
