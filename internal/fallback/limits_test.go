package fallback

import (
	"cmp"
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// limitUsage sets the named logins' usage limits.
func (w *loginWorld) limitUsage(t *testing.T, limits map[string]int) {
	t.Helper()
	for name, percent := range limits {
		login := w.logins[name]
		if err := w.db.SetAgentLoginUsageLimit(t.Context(), login.Member, "claude", cmp.Or(login.Login, domain.DefaultLogin), percent); err != nil {
			t.Fatal(err)
		}
	}
}

// A login that reads its owner's usage limit is passed over like one at 95%,
// as the login a launch starts from and as the one it falls back on.
func TestALoginAtItsUsageLimitIsPassedOver(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limits  map[string]int
		credits []string
		usage   map[string]float64
		want    string
	}{
		{"below its limit", map[string]int{"Lena/default": 60}, nil, map[string]float64{"Lena/default": 59, "Lena/work": 0}, "Lena/default"},
		{"at its limit", map[string]int{"Lena/default": 60}, nil, map[string]float64{"Lena/default": 60, "Lena/work": 0}, "Lena/work"},
		{"no limit, at 94", nil, nil, map[string]float64{"Lena/default": 94, "Lena/work": 0}, "Lena/default"},
		{"no limit, at 95", nil, nil, map[string]float64{"Lena/default": 95, "Lena/work": 0}, "Lena/work"},
		{"a candidate below its limit", map[string]int{"Lena/work": 60}, nil, map[string]float64{"Lena/default": 97, "Lena/work": 59, "Lena/spare": 0}, "Lena/work"},
		{"a candidate at its limit", map[string]int{"Lena/work": 60}, nil, map[string]float64{"Lena/default": 97, "Lena/work": 60, "Lena/spare": 80}, "Lena/spare"},
		{"nothing else left", map[string]int{"Lena/default": 60, "Lena/work": 60}, nil,
			map[string]float64{"Lena/default": 70, "Lena/work": 70, "Lena/spare": 97, "Ada/default": 97, "Bo/default": 97}, "Lena/default"},
		{"another account by its reading, not its room", map[string]int{"Ada/default": 60}, nil,
			map[string]float64{"Lena/default": 97, "Lena/work": 97, "Lena/spare": 97, "Ada/default": 50, "Bo/default": 55}, "Ada/default"},
		{"another account at its limit", map[string]int{"Ada/default": 40}, nil,
			map[string]float64{"Lena/default": 97, "Lena/work": 97, "Lena/spare": 97, "Ada/default": 50, "Bo/default": 55}, "Bo/default"},
		{"credits on, at a lower limit", map[string]int{"Lena/default": 80}, []string{"Lena/default"}, map[string]float64{"Lena/default": 85, "Lena/work": 0}, "Lena/work"},
		{"credits on, at the plan limit and a lower one", map[string]int{"Lena/default": 80}, []string{"Lena/default"}, map[string]float64{"Lena/default": 97, "Lena/work": 0}, "Lena/work"},
		{"credits on for a candidate with a lower limit", map[string]int{"Lena/work": 80}, []string{"Lena/work"}, map[string]float64{"Lena/default": 97, "Lena/work": 97, "Lena/spare": 0}, "Lena/spare"},
		{"credits on, no limit", nil, []string{"Lena/default"}, map[string]float64{"Lena/default": 97, "Lena/work": 0}, "Lena/default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An added login keeps the default login's row, which holds its limit.
			w := newLoginWorld(t, "Lena/work", "Lena/spare", "Ada/off", "Bo/off")
			for _, name := range []string{"Ada/off", "Bo/off"} {
				if err := w.db.SetAgentLoginAutomatic(t.Context(), w.logins[name].Member, "claude", w.logins[name].Login, false); err != nil {
					t.Fatal(err)
				}
			}
			w.limitUsage(t, tc.limits)
			w.spendCredits(t, tc.credits...)
			if got := w.choose(t, "Lena/default", tc.usage, nil); got != tc.want {
				t.Fatalf("chose %s; want %s", got, tc.want)
			}
		})
	}
}

// weeklyUsage answers every login with a five-hour window at 10% and, for
// those it names, a seven-day one.
type weeklyUsage map[domain.Account]float64

func (u weeklyUsage) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u weeklyUsage) ReadLogin(_ context.Context, login domain.Account, _ bool) ([]quota.Provider, error) {
	return []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{
		{ID: "five_hour", UsedPercent: 10}, {ID: "seven_day", UsedPercent: u[login]}, {ID: "seven_day_opus", UsedPercent: 99},
	}}}, nil
}

// A move goes by the same limit, on either window, and a usage limit below
// 100 leaves no credits to move to.
func TestMeasureNextPassesOverALoginAtItsUsageLimit(t *testing.T) {
	w := newLoginWorld(t, "Lena/work", "Lena/spare")
	w.limitUsage(t, map[string]int{"Lena/work": 60})
	w.spendCredits(t, "Lena/work")
	from, work := w.logins["Lena/default"], w.logins["Lena/work"]
	for _, tc := range []struct {
		weekly float64
		want   string
	}{{59, "Lena/work"}, {60, "Lena/spare"}, {97, "Lena/spare"}} {
		measured, err := MeasureNext(t.Context(), w.db, weeklyUsage{work: tc.weekly}, w.ids["Lena"], from, nil, "claude", domain.AccountFallback{})
		if err != nil {
			t.Fatal(err)
		}
		got, excluded := Select(t.Context(), w.db, measured, w.ids["Lena"], from, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
		if excluded != nil || w.name(got) != tc.want {
			t.Errorf("with work's week at %v%% moved to %s, %v; want %s", tc.weekly, w.name(got), excluded, tc.want)
		}
	}
}

// Select goes by the limit as it is under the mutex: one lowered since
// Measure read the usage exhausts the login, on plan usage or on credits, and
// measured says so to the caller. A requested login that read below its limit
// had no candidate measured, so the launch stays on it.
func TestSelectChecksTheUsageLimitAgain(t *testing.T) {
	for _, tc := range []struct {
		name, login string
		used        float64
		credits     bool
		lowered     int
		exhausted   bool
		want        string
	}{
		{"a candidate", "Lena/work", 70, false, 60, true, "Lena/spare"},
		{"a candidate, still below", "Lena/work", 70, false, 75, false, "Lena/work"},
		{"a candidate on credits", "Lena/work", 97, true, 80, true, "Lena/spare"},
		{"the requested login on credits", "Lena/default", 97, true, 80, true, "Lena/work"},
		{"the requested login", "Lena/default", 70, false, 60, true, "Lena/default"},
		{"the requested login, still below", "Lena/default", 70, false, 75, false, "Lena/default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work", "Lena/spare")
			if tc.credits {
				w.spendCredits(t, tc.login)
			}
			lena, requested, login := w.ids["Lena"], w.logins["Lena/default"], w.logins[tc.login]
			usage := usageByLogin{requested: 97, w.logins["Lena/work"]: 0, w.logins["Lena/spare"]: 0}
			usage[login] = tc.used
			measured, err := Measure(t.Context(), w.db, usage, lena, requested, "claude", domain.AccountFallback{})
			if err != nil || measured[login] >= ExhaustedPercent {
				t.Fatalf("measured %v, %v; want %s with usage left", measured, err, tc.login)
			}
			w.limitUsage(t, map[string]int{tc.login: tc.lowered})
			got, excluded := Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
			if excluded != nil || w.name(got) != tc.want || measured[login] >= ExhaustedPercent != tc.exhausted {
				t.Fatalf("chose %s, %v, with %s measured %v; want %s, exhausted %v", w.name(got), excluded, tc.login, measured[login], tc.want, tc.exhausted)
			}
		})
	}
}

// An owner who raises a login's usage limit while the usage is read gets the
// login back in its place, at its raw reading, before a later one that would
// spend usage credits. One still at its limit stays exhausted.
func TestSelectTakesALoginWhoseUsageLimitWasRaised(t *testing.T) {
	for _, tc := range []struct {
		name    string
		used    float64
		credits bool
		raised  int
		want    string
		value   float64
	}{
		{"to no limit", 70, false, 100, "Lena/work", 70},
		{"above its reading", 70, false, 75, "Lena/work", 70},
		{"to its reading", 70, false, 70, "Lena/spare", 100},
		{"below its reading", 70, false, 65, "Lena/spare", 100},
		{"not at all", 70, false, 60, "Lena/spare", 100},
		{"at the plan limit", 97, false, 100, "Lena/spare", 97},
		{"at the plan limit, on credits", 97, true, 100, "Lena/work", OnCredits},
		{"at the plan limit, on credits it may not reach", 97, true, 90, "Lena/spare", 100},
	} {
		for _, move := range []bool{false, true} {
			t.Run(map[bool]string{false: "launch ", true: "move "}[move]+tc.name, func(t *testing.T) {
				w := newLoginWorld(t, "Lena/work", "Lena/spare")
				w.limitUsage(t, map[string]int{"Lena/work": 60})
				w.spendCredits(t, "Lena/spare")
				if tc.credits {
					w.spendCredits(t, "Lena/work")
				}
				lena, from, work := w.ids["Lena"], w.logins["Lena/default"], w.logins["Lena/work"]
				usage := usageByLogin{from: 97, work: tc.used, w.logins["Lena/spare"]: 97}
				var measured Measured
				var err error
				if move {
					measured, err = MeasureNext(t.Context(), w.db, usage, lena, from, nil, "claude", domain.AccountFallback{})
				} else {
					measured, err = Measure(t.Context(), w.db, usage, lena, from, "claude", domain.AccountFallback{})
				}
				if err != nil || measured[work] < ExhaustedPercent {
					t.Fatalf("measured %v, %v; want work exhausted at its limit of 60", measured, err)
				}
				w.limitUsage(t, map[string]int{"Lena/work": tc.raised})
				got, excluded := Select(t.Context(), w.db, measured, lena, from, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
				noneHeld(t, measured)
				if excluded != nil || w.name(got) != tc.want || measured[work] != tc.value {
					t.Fatalf("chose %s, %v, with work measured %v; want %s, work at %v", w.name(got), excluded, measured[work], tc.want, tc.value)
				}
			})
		}
	}
}

// The login a launch starts from stays its start once its limit is raised
// above what it read.
func TestSelectKeepsARequestedLoginWhoseUsageLimitWasRaised(t *testing.T) {
	w := newLoginWorld(t, "Lena/work")
	w.limitUsage(t, map[string]int{"Lena/default": 60})
	lena, requested := w.ids["Lena"], w.logins["Lena/default"]
	measured, err := Measure(t.Context(), w.db, usageByLogin{requested: 70, w.logins["Lena/work"]: 0}, lena, requested, "claude", domain.AccountFallback{})
	if err != nil {
		t.Fatal(err)
	}
	w.limitUsage(t, map[string]int{"Lena/default": 100})
	got, excluded := Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
	if excluded != nil || got != requested || measured[requested] != 70 {
		t.Fatalf("chose %s, %v, measured %v; want Lena/default at 70", w.name(got), excluded, measured[requested])
	}
}

// noneHeld checks that Select left no reading held over 100 for its caller.
func noneHeld(t *testing.T, measured Measured) {
	t.Helper()
	for account, used := range measured {
		if used > 100 {
			t.Errorf("%s is left measured %v after the choice; want at most 100", account, used)
		}
	}
}

// A login at its usage limit that goes while the usage is read gains nothing
// from the reading kept for a raised limit: neither one removed, which has no
// limit any more, nor one its owner takes off automatic use or shares.
func TestSelectKeepsALoginThatWentExhausted(t *testing.T) {
	remove := func(t *testing.T, w *loginWorld, login domain.Account) {
		if err := w.db.DeleteAgentLogin(t.Context(), login.Member, "claude", login.Login); err != nil {
			t.Fatal(err)
		}
	}
	manual := func(t *testing.T, w *loginWorld, login domain.Account) {
		if err := w.db.SetAgentLoginAutomatic(t.Context(), login.Member, "claude", login.Login, false); err != nil {
			t.Fatal(err)
		}
	}
	unshare := func(t *testing.T, w *loginWorld, login domain.Account) {
		if err := w.db.SetAgentLoginShared(t.Context(), login.Member, "claude", login.Login, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, requested, login string
		raised                 bool
		went                   func(*testing.T, *loginWorld, domain.Account)
		want                   string
	}{
		{"the requested login removed", "Lena/work", "Lena/work", false, remove, "Lena/default"},
		{"the requested login off automatic, its limit raised", "Lena/work", "Lena/work", true, manual, "Lena/default"},
		{"a teammate's requested login off shares, its limit raised", "Ada/work", "Ada/work", true, unshare, "Ada/default"},
		{"a candidate removed", "Lena/default", "Lena/work", false, remove, "Lena/spare"},
		{"a candidate off automatic, its limit raised", "Lena/default", "Lena/work", true, manual, "Lena/spare"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work", "Lena/spare", "Ada/work")
			w.limitUsage(t, map[string]int{tc.login: 60})
			lena, requested, login := w.ids["Lena"], w.logins[tc.requested], w.logins[tc.login]
			usage := usageByLogin{w.logins["Lena/default"]: 10, w.logins["Lena/spare"]: 20, w.logins["Ada/default"]: 10}
			if requested != login {
				usage[requested] = 97
			}
			usage[login] = 70
			measured, err := Measure(t.Context(), w.db, usage, lena, requested, "claude", domain.AccountFallback{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.raised {
				w.limitUsage(t, map[string]int{tc.login: 100})
			}
			tc.went(t, w, login)
			got, excluded := Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
			noneHeld(t, measured)
			if excluded != nil || w.name(got) != tc.want || measured[login] != 100 {
				t.Fatalf("chose %s, %v, with %s measured %v; want %s, and it exhausted at 100", w.name(got), excluded, tc.login, measured[login], tc.want)
			}
		})
	}
}

// The only login of a member keeps no row once its settings are as they
// start: a default login whose limit goes back to 100 as the last added one
// is removed has usage left by its reading.
func TestSelectJudgesALoneDefaultLoginWithoutARow(t *testing.T) {
	w := newLoginWorld(t, "Lena/work")
	w.limitUsage(t, map[string]int{"Lena/default": 60})
	lena, requested, work := w.ids["Lena"], w.logins["Lena/default"], w.logins["Lena/work"]
	measured, err := Measure(t.Context(), w.db, usageByLogin{requested: 70, w.logins["Ada/default"]: 0}, lena, requested, "claude", domain.AccountFallback{})
	if err != nil {
		t.Fatal(err)
	}
	w.limitUsage(t, map[string]int{"Lena/default": 100})
	if err = w.db.DeleteAgentLogin(t.Context(), lena, "claude", work.Login); err != nil {
		t.Fatal(err)
	}
	if rows, listErr := w.db.ListAgentLogins(t.Context(), lena, "claude"); listErr != nil || len(rows) != 0 {
		t.Fatalf("Lena's logins = %v, %v; want no row", rows, listErr)
	}
	got, excluded := Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, nil)
	noneHeld(t, measured)
	if excluded != nil || got != requested || measured[requested] != 70 {
		t.Fatalf("chose %s, %v, measured %v; want Lena/default at 70", w.name(got), excluded, measured[requested])
	}
}

// A login's run-out is noted without the mutex Select runs under, so Select
// reads the mark when it comes to the login: credits refused while an earlier
// candidate is checked are not chosen.
func TestSelectSeesARunOutNotedWhileItChecksACandidate(t *testing.T) {
	for _, limit := range []int{100, 60} {
		w := newLoginWorld(t, "Lena/unread", "Lena/work", "Lena/spare")
		w.spendCredits(t, "Lena/work")
		w.limitUsage(t, map[string]int{"Lena/work": limit})
		lena, requested, work := w.ids["Lena"], w.logins["Lena/default"], w.logins["Lena/work"]
		t.Cleanup(func() { ForgetRunOuts(lena, "claude") })
		usage := usageByLogin{requested: 100, work: 97, w.logins["Lena/spare"]: 20}
		measured, err := Measure(t.Context(), w.db, usage, lena, requested, "claude", domain.AccountFallback{})
		if err != nil {
			t.Fatal(err)
		}
		w.limitUsage(t, map[string]int{"Lena/work": 100})
		got, excluded := Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, domain.AccountFallback{}, func(_ context.Context, account domain.Account) (bool, error) {
			if account == w.logins["Lena/unread"] {
				NoteRunOut(work, "claude", time.Now())
				return false, nil
			}
			return true, nil
		})
		noneHeld(t, measured)
		if excluded != nil || w.name(got) != "Lena/spare" || measured[work] != 100 {
			t.Errorf("with work's limit at %d when measured, chose %s, %v, with work measured %v; want Lena/spare, and work exhausted at 100", limit, w.name(got), excluded, measured[work])
		}
	}
}

// Whatever ends the choice, no reading stays held: a start with usage left
// returns before the candidates are judged, and a failed listing judges none.
func TestSelectLeavesNoReadingHeldOnAnyReturn(t *testing.T) {
	for _, name := range []string{"the start keeps its credits", "the candidates cannot be listed", "automatic changes are off"} {
		t.Run(name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work")
			w.limitUsage(t, map[string]int{"Lena/work": 60})
			lena, requested := w.ids["Lena"], w.logins["Lena/default"]
			policy := domain.AccountFallback{}
			if name == "the start keeps its credits" {
				w.spendCredits(t, "Lena/default")
			}
			measured, err := Measure(t.Context(), w.db, usageByLogin{requested: 97, w.logins["Lena/work"]: 70}, lena, requested, "claude", policy)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "the candidates cannot be listed":
				if err = w.db.Close(); err != nil {
					t.Fatal(err)
				}
			case "automatic changes are off":
				policy.Disabled = true
			}
			if got, _ := Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, policy, nil); got != requested {
				t.Fatalf("chose %s; want Lena/default", w.name(got))
			}
			noneHeld(t, measured)
		})
	}
}

// A login's own limit judges the windows a choice goes by; any other window
// only runs out at the plan's.
func TestSpent(t *testing.T) {
	now := time.Now()
	past, ahead := now.Add(-time.Minute), now.Add(time.Hour)
	for _, tc := range []struct {
		window quota.Window
		limit  int
		want   bool
	}{
		{quota.Window{ID: "five_hour", UsedPercent: 60, ResetsAt: &ahead}, 60, true},
		{quota.Window{ID: "seven_day", UsedPercent: 60}, 60, true},
		{quota.Window{ID: "five_hour", UsedPercent: 59, ResetsAt: &ahead}, 60, false},
		{quota.Window{ID: "five_hour", UsedPercent: 60, ResetsAt: &past}, 60, false},
		{quota.Window{ID: "seven_day_opus", UsedPercent: 60}, 60, false},
		{quota.Window{ID: "seven_day_opus", UsedPercent: 95}, 60, true},
		{quota.Window{ID: "five_hour", UsedPercent: 94}, 100, false},
		{quota.Window{ID: "five_hour", UsedPercent: 95}, 100, true},
	} {
		if got := Spent(tc.window, "claude", tc.limit, now); got != tc.want {
			t.Errorf("Spent(%s at %v%%, limit %d) = %v; want %v", tc.window.ID, tc.window.UsedPercent, tc.limit, got, tc.want)
		}
	}
}
