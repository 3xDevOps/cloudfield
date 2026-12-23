package fallback

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// modelUsage answers each login's windows by model, "" being the five-hour
// one and "past <model>" one that has reset; a login without an entry has no
// readable usage.
type modelUsage map[domain.Account]map[string]float64

func (u modelUsage) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u modelUsage) ReadLogin(_ context.Context, login domain.Account, _ bool) ([]quota.Provider, error) {
	used, ok := u[login]
	if !ok {
		return []quota.Provider{{Provider: "claude", Status: "unsupported"}}, nil
	}
	provider := quota.Provider{Provider: "claude", Status: "ok"}
	for model, percent := range used {
		window := quota.Window{ID: cmp.Or(model, "five_hour"), UsedPercent: percent}
		var reset bool
		if window.Model, reset = strings.CutPrefix(model, "past "); reset {
			past := time.Now().Add(-time.Minute)
			window.ResetsAt = &past
		}
		provider.Windows = append(provider.Windows, window)
	}
	return []quota.Provider{provider}, nil
}

type figures = map[string]map[string]float64

// modelLaunch is one unnamed launch of Lena's on the first login she keeps.
type modelLaunch struct {
	model      string
	requested  string
	usage      figures
	perUse     []string
	payer      string
	policy     domain.AccountFallback
	launchable Launchable
	meanwhile  func()
	settled    func(Measured)
}

func (w *loginWorld) launch(t *testing.T, l modelLaunch) (string, error) {
	t.Helper()
	usage := modelUsage{}
	for name, used := range l.usage {
		usage[w.logins[name]] = used
	}
	m := &ModelLaunch{Model: l.model, Payer: func() (string, error) { return l.payer, nil }}
	m.UsageUnknown = func(_ context.Context, _ domain.MemberID, account domain.Account, _ string) (bool, error) {
		return slices.Contains(l.perUse, w.name(account)), nil
	}
	lena, requested := w.ids["Lena"], w.logins[cmp.Or(l.requested, "Lena/default")]
	measured, err := m.MeasureStart(t.Context(), w.db, usage, lena, requested, "claude", l.policy, slices.Contains(l.perUse, w.name(requested)) && l.payer == "")
	if err != nil {
		t.Fatal(err)
	}
	if l.meanwhile != nil {
		l.meanwhile()
	}
	got, excluded, refusal := m.Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, l.policy, l.launchable)
	noneHeld(t, measured)
	if l.settled != nil {
		l.settled(measured)
	}
	if excluded != nil {
		t.Logf("excluded: %v", excluded)
	}
	return w.name(got), refusal
}

// A launch goes down the login order to the first login that can serve the
// model it asks for, and a login out of one model serves the others.
func TestALaunchTakesTheFirstLoginThatServesItsModel(t *testing.T) {
	opusOut := figures{"Lena/default": {"": 10, "Opus": 100, "Sonnet": 20}, "Lena/work": {"": 97, "Opus": 97}, "Lena/spare": {"": 0}}
	for _, tc := range []struct {
		name    string
		launch  modelLaunch
		credits []string
		limits  map[string]int
		want    string
	}{
		{"opus used up goes to the login on credits", modelLaunch{model: "opus", usage: opusOut}, []string{"Lena/work"}, nil, "Lena/work"},
		{"sonnet left stays", modelLaunch{model: "sonnet", usage: opusOut}, []string{"Lena/work"}, nil, "Lena/default"},
		{"a full id", modelLaunch{model: "claude-opus-5-5[1m]", usage: opusOut}, []string{"Lena/work"}, nil, "Lena/work"},
		{"no model stays", modelLaunch{usage: opusOut}, []string{"Lena/work"}, nil, "Lena/default"},
		{"a model without a figure stays", modelLaunch{model: "haiku", usage: opusOut}, []string{"Lena/work"}, nil, "Lena/default"},
		{"no figure for the model: the general windows decide", modelLaunch{model: "opus", usage: figures{"Lena/default": {"": 97}, "Lena/work": {"": 20}}}, nil, nil, "Lena/work"},
		{"a candidate out of the model", modelLaunch{model: "opus", usage: figures{"Lena/default": {"": 97}, "Lena/work": {"": 0, "Opus": 95}, "Lena/spare": {"": 80}}}, nil, nil, "Lena/spare"},
		{"the model's figure left, the general one used up", modelLaunch{model: "opus", usage: figures{"Lena/default": {"": 96, "Opus": 5}, "Lena/work": {"": 80}}}, nil, nil, "Lena/work"},
		{"credits on for the start", modelLaunch{model: "opus", usage: opusOut}, []string{"Lena/default"}, nil, "Lena/default"},
		{"the percent limit on the model's figure", modelLaunch{model: "opus", usage: figures{"Lena/default": {"": 10, "Opus": 60}, "Lena/work": {"": 80}}}, nil, map[string]int{"Lena/default": 60}, "Lena/work"},
		{"below the percent limit", modelLaunch{model: "opus", usage: figures{"Lena/default": {"": 10, "Opus": 59}, "Lena/work": {"": 0}}}, nil, map[string]int{"Lena/default": 60}, "Lena/default"},
		{"a figure from model_scoped", modelLaunch{model: "fable", usage: figures{"Lena/default": {"": 10, "Fable 5": 100}, "Lena/work": {"": 20, "Fable 5": 5}}}, nil, nil, "Lena/work"},
		{"another account by its reading of the model", modelLaunch{model: "opus", usage: figures{
			"Lena/default": {"": 97}, "Lena/work": {"": 97}, "Lena/spare": {"": 97}, "Ada/default": {"": 10, "Opus": 80}, "Bo/default": {"": 50, "Opus": 60}}}, nil, nil, "Bo/default"},
		{"no fallback", modelLaunch{model: "opus", usage: opusOut, policy: domain.AccountFallback{Disabled: true}}, nil, nil, "Lena/default"},
		{"a variable pays", modelLaunch{model: "opus", usage: opusOut, payer: "ANTHROPIC_API_KEY signs the agent in"}, nil, nil, "Lena/default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work", "Lena/spare")
			w.spendCredits(t, tc.credits...)
			w.limitUsage(t, tc.limits)
			if got, refusal := w.launch(t, tc.launch); refusal != nil || got != tc.want {
				t.Fatalf("chose %s, refusal %v; want %s", got, refusal, tc.want)
			}
		})
	}
}

// A login billed per use serves a model as it serves any launch: for one
// that no login with usage known to be left can serve, never before a
// subscription.
func TestALoginBilledPerUseServesAModelLast(t *testing.T) {
	left := map[string]float64{"": 10, "Opus": 5}
	out := map[string]float64{"": 10, "Opus": 100}
	spent := map[string]float64{"": 97}
	for _, tc := range []struct {
		name    string
		launch  modelLaunch
		credits []string
		want    string
	}{
		{"after an unreadable subscription", modelLaunch{model: "opus", usage: figures{"Lena/default": out, "Ada/default": spent, "Bo/default": spent}}, nil, "Lena/work"},
		{"even with a spurious usage reading", modelLaunch{model: "opus", usage: figures{"Lena/default": out, "Lena/console": left, "Lena/work": left}}, nil, "Lena/work"},
		{"as the start before an unreadable subscription", modelLaunch{model: "opus", requested: "Lena/console", usage: figures{"Lena/default": out, "Ada/default": spent, "Bo/default": spent}}, nil, "Lena/work"},
		{"after a later subscription", modelLaunch{model: "opus", usage: figures{"Lena/default": out, "Lena/work": left}}, nil, "Lena/work"},
		{"after a later login on credits", modelLaunch{model: "opus", usage: figures{"Lena/default": out, "Lena/work": out}}, []string{"Lena/work"}, "Lena/work"},
		{"after another account", modelLaunch{model: "opus", usage: figures{"Lena/default": out, "Lena/work": out, "Ada/default": left, "Bo/default": spent}}, nil, "Ada/default"},
		{"when no subscription is left", modelLaunch{model: "opus", usage: figures{"Lena/default": out, "Lena/work": out, "Ada/default": out, "Bo/default": spent}}, nil, "Lena/console"},
		{"as the start", modelLaunch{model: "opus", requested: "Lena/console", usage: figures{"Lena/default": out, "Lena/work": left}}, nil, "Lena/work"},
		{"as the start when no subscription is left", modelLaunch{model: "opus", requested: "Lena/console", usage: figures{"Lena/default": out, "Lena/work": out, "Ada/default": out, "Bo/default": out}}, nil, "Lena/console"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/console", "Lena/work")
			w.spendCredits(t, tc.credits...)
			tc.launch.perUse = []string{"Lena/console"}
			if got, refusal := w.launch(t, tc.launch); refusal != nil || got != tc.want {
				t.Fatalf("chose %s, refusal %v; want %s", got, refusal, tc.want)
			}
		})
	}
}

// A launch is refused once no login can serve and the model's own figure
// ruled one out. Without such a figure it starts where it was going to.
func TestALaunchNoLoginCanServeIsRefused(t *testing.T) {
	out := map[string]float64{"": 10, "Opus": 95, "Sonnet": 20}
	spent := map[string]float64{"": 97}
	others := func(f figures) figures {
		f["Ada/default"], f["Bo/default"] = spent, spent
		return f
	}
	refused := func(context.Context, domain.Account) (bool, error) { return false, nil }
	failed := func(context.Context, domain.Account) (bool, error) { return false, errors.New("unreadable") }
	for _, tc := range []struct {
		name    string
		launch  modelLaunch
		credits []string
		limits  map[string]int
		refused string
	}{
		{"every login out of it", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": out})}, nil, nil, "Opus"},
		{"the start out of it, the next used up", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": spent})}, nil, nil, "Opus"},
		{"the start only used up, the next out of it", modelLaunch{model: "opus", usage: others(figures{"Lena/default": {"": 96, "Opus": 40}, "Lena/work": out})}, nil, nil, ""},
		{"only a teammate's login out of it", modelLaunch{model: "opus", usage: figures{"Lena/default": {"": 96, "Opus": 40}, "Lena/work": spent, "Ada/default": spent, "Bo/default": out}}, nil, nil, ""},
		{"a window reset", modelLaunch{model: "opus", usage: others(figures{"Lena/default": {"": 97, "past Opus": 100}, "Lena/work": spent})}, nil, nil, ""},
		{"several versions of an alias", modelLaunch{model: "fable", usage: others(figures{"Lena/default": {"": 97, "Fable 5.1": 100, "Fable 5.2": 5}, "Lena/work": spent})}, nil, nil, ""},
		{"a model_scoped figure", modelLaunch{model: "fable", usage: others(figures{"Lena/default": {"": 1, "Fable 5": 100}, "Lena/work": spent})}, nil, nil, "Fable 5"},
		{"used up at a lower limit too", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": out})}, []string{"Lena/default"}, map[string]int{"Lena/default": 60, "Lena/work": 60}, "Opus"},
		{"every login used up, no figure", modelLaunch{model: "opus", usage: others(figures{"Lena/default": spent, "Lena/work": spent})}, nil, nil, ""},
		{"held back by their owner's limit alone", modelLaunch{model: "opus", usage: others(figures{"Lena/default": {"": 10, "Opus": 70}, "Lena/work": {"": 10, "Opus": 70}})}, nil, map[string]int{"Lena/default": 60, "Lena/work": 60}, ""},
		{"another model", modelLaunch{model: "haiku", usage: others(figures{"Lena/default": {"": 97, "Opus": 100}, "Lena/work": out}), launchable: refused}, nil, nil, ""},
		{"no model", modelLaunch{usage: others(figures{"Lena/default": {"": 97, "Opus": 100}, "Lena/work": out}), launchable: refused}, nil, nil, ""},
		{"one unreadable", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out})}, nil, nil, ""},
		{"no fallback", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": out}), policy: domain.AccountFallback{Disabled: true}}, nil, nil, ""},
		{"a variable pays", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": out}), payer: "ANTHROPIC_API_KEY signs the agent in"}, nil, nil, ""},
		{"usage left on a login that cannot run", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": {"": 5}}), launchable: refused}, nil, nil, "Opus"},
		{"usage left on a login that cannot be checked", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": {"": 5}}), launchable: failed}, nil, nil, ""},
		{"out of it only on a login that cannot run", modelLaunch{model: "opus", usage: others(figures{"Lena/default": spent, "Lena/work": out}), launchable: refused}, nil, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work")
			w.limitUsage(t, tc.limits)
			w.spendCredits(t, tc.credits...)
			_, refusal := w.launch(t, tc.launch)
			var none *NoModelUsageError
			if errors.As(refusal, &none) != (tc.refused != "") {
				t.Fatalf("refusal %v; want one for %q", refusal, tc.refused)
			}
			if want := "No login has " + tc.refused + " usage left; choose another model"; tc.refused != "" && refusal.Error() != want {
				t.Fatalf("refusal %q; want %q", refusal, want)
			}
		})
	}
}

// The model's figure is held and judged again under the mutex as any other
// reading is.
func TestSelectJudgesAModelsFigureAgain(t *testing.T) {
	limit := func(percent int) func(*testing.T, *loginWorld) {
		return func(t *testing.T, w *loginWorld) { w.limitUsage(t, map[string]int{"Lena/default": percent}) }
	}
	runOut := func(t *testing.T, w *loginWorld) {
		NoteRunOut(w.logins["Lena/default"], "claude", time.Now())
		t.Cleanup(func() { ForgetRunOuts(w.ids["Lena"], "claude") })
	}
	for _, tc := range []struct {
		name      string
		opus      float64
		credits   bool
		limit     int
		work      float64
		meanwhile func(*testing.T, *loginWorld)
		want      string
		settled   float64
		refused   bool
	}{
		{"limit raised above it", 70, false, 60, 20, limit(75), "Lena/default", 70, false},
		{"limit raised to it", 70, false, 60, 20, limit(70), "Lena/work", 100, false},
		{"limit raised below it", 70, false, 60, 20, limit(65), "Lena/work", 100, false},
		{"limit lowered to it", 70, true, 60, 97, limit(70), "Lena/default", 100, false},
		{"credits kept", 100, true, 100, 20, func(*testing.T, *loginWorld) {}, "Lena/default", OnCredits, false},
		{"credits run out, another left", 100, true, 100, 20, runOut, "Lena/work", 100, false},
		{"credits run out, none left", 100, true, 100, 97, runOut, "Lena/default", 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work")
			w.limitUsage(t, map[string]int{"Lena/default": tc.limit})
			if tc.credits {
				w.spendCredits(t, "Lena/default")
			}
			spent := map[string]float64{"": 97}
			got, refusal := w.launch(t, modelLaunch{model: "opus", meanwhile: func() { tc.meanwhile(t, w) },
				usage: figures{"Lena/default": {"": 10, "Opus": tc.opus}, "Lena/work": {"": tc.work}, "Ada/default": spent, "Bo/default": spent},
				settled: func(measured Measured) {
					if used := measured[w.logins["Lena/default"]]; used != tc.settled {
						t.Errorf("the default login settled at %v; want %v", used, tc.settled)
					}
				}})
			if got != tc.want || (refusal != nil) != tc.refused {
				t.Fatalf("chose %s, refusal %v; want %s, refused %v", got, refusal, tc.want, tc.refused)
			}
		})
	}
}

func TestClaudeModelRefusalSurvivesCachedUsage(t *testing.T) {
	w := newLoginWorld(t, "Lena/work", "Lena/spare")
	first, next := w.logins["Lena/default"], w.logins["Lena/work"]
	t.Cleanup(func() { ForgetRunOuts(first.Member, "claude") })
	w.spendCredits(t, "Lena/default", "Lena/work")
	NoteModelRunOut(first, "opus", nil, time.Now())
	NoteModelRunOut(next, "claude-opus-5-5", nil, time.Now())
	NoteUsage(first, []quota.Provider{{Provider: "claude", Status: "ok", CheckedAt: time.Now().Add(-time.Minute), Windows: []quota.Window{{ID: "five_hour", UsedPercent: 1}}}})
	usage := figures{"Lena/default": {"": 1}, "Lena/work": {"": 2}, "Lena/spare": {"": 3}}
	for _, tc := range []struct {
		launch modelLaunch
		want   string
	}{
		{modelLaunch{model: "opus", usage: usage}, "Lena/spare"},
		{modelLaunch{model: "claude-opus-5-5[1m]", usage: usage}, "Lena/spare"},
		{modelLaunch{model: "claude-opus-5-4", usage: usage}, "Lena/work"},
		{modelLaunch{model: "sonnet", usage: usage}, "Lena/default"},
		{modelLaunch{model: "opus", usage: usage, payer: "workspace variable"}, "Lena/default"},
		{modelLaunch{model: "opus", usage: usage, policy: domain.AccountFallback{Disabled: true}}, "Lena/default"},
		{modelLaunch{model: "opus", usage: figures{"Lena/spare": {"": 3}}, perUse: []string{"Lena/default"}}, "Lena/spare"},
	} {
		if got, refusal := w.launch(t, tc.launch); got != tc.want || refusal != nil {
			t.Errorf("%s chose %s, refusal %v; want %s", tc.launch.model, got, refusal, tc.want)
		}
	}
	for _, login := range []string{"Lena/spare", "Ada/default", "Bo/default"} {
		usage[login] = map[string]float64{"": 100}
	}
	if got, refusal := w.launch(t, modelLaunch{model: "opus", usage: usage}); refusal != nil || got != "Lena/default" {
		t.Fatalf("a hold alone refused a launch: %s, %v", got, refusal)
	}
	ForgetRunOuts(first.Member, "claude")
	if got, refusal := w.launch(t, modelLaunch{model: "opus", usage: usage}); got != "Lena/default" || refusal != nil {
		t.Fatalf("after removal chose %s, refusal %v", got, refusal)
	}
}

func TestClaudeModelRefusalExpiresAtMatchingReset(t *testing.T) {
	now := time.Now()
	soon, later, past := now.Add(time.Minute), now.Add(time.Hour), now.Add(-time.Minute)
	account := domain.AccountOf("test-owner")
	t.Cleanup(func() { ForgetRunOuts(account.Member, "claude") })
	m := ModelLaunch{Model: "claude-fable-5-2", asked: true}
	for _, tc := range []struct {
		status string
		reset  *time.Time
		used   float64
		until  time.Time
	}{
		{"ok", &soon, 95, soon},
		{"ok", &later, 100, later},
		{"ok", &past, 100, now.Add(runOutFor)},
		{"ok", &later, 20, now.Add(runOutFor)},
		{"stale", &later, 100, now.Add(runOutFor)},
		{"ok", nil, 100, now.Add(runOutFor)},
	} {
		NoteModelRunOut(account, m.Model, []quota.Provider{{Provider: "claude", Status: tc.status, Windows: []quota.Window{
			{ID: "five_hour", UsedPercent: 20, ResetsAt: &later},
			{Model: "Fable 5.1", UsedPercent: 100, ResetsAt: &later},
			{Model: "Fable 5.2", UsedPercent: tc.used, ResetsAt: tc.reset},
		}}}, now)
		got := ModelRefusals(account)[m.Model]
		if !got.Until.Equal(tc.until) || got.KnownReset != (tc.reset != nil && tc.reset.Equal(tc.until)) {
			t.Errorf("refusal %+v for %s at %v%% with reset %v", got, tc.status, tc.used, tc.reset)
		}
		if got.KnownReset {
			NoteModelRunOut(account, m.Model, nil, now.Add(time.Second))
		}
		if !m.refused(account, tc.until.Add(-time.Nanosecond)) || m.refused(account, tc.until) {
			t.Errorf("%s at %v%% with reset %v: want refusal until %v", tc.status, tc.used, tc.reset, tc.until)
		}
	}
}

func TestClaudeOnlyPerUseLogin(t *testing.T) {
	w := newLoginWorld(t)
	launch := modelLaunch{model: "opus", perUse: []string{"Lena/default"}, policy: domain.AccountFallback{Order: []domain.MemberID{w.ids["Ada"]}}}
	if got, err := w.launch(t, launch); got != "Ada/default" || err != nil {
		t.Fatalf("shared subscription unreadable: %s, %v", got, err)
	}
	launch.usage = figures{"Ada/default": {"Opus": 100}}
	if got, err := w.launch(t, launch); got != "Lena/default" || err != nil {
		t.Fatalf("sole per-use choice: %s, %v", got, err)
	}
}

func TestClaudeSharedSubscriptionBeforeSharedConsole(t *testing.T) {
	w := newLoginWorld(t, "Ada/console")
	ada, bo := w.ids["Ada"], w.ids["Bo"]
	for _, order := range [][]domain.MemberID{nil, {ada, bo}, {bo, ada}} {
		got, err := w.launch(t, modelLaunch{
			model: "opus", perUse: []string{"Ada/console"}, policy: domain.AccountFallback{Order: order},
			usage: figures{"Lena/default": {"Opus": 100}, "Ada/default": {"Opus": 100}},
		})
		if err != nil || got != "Bo/default" {
			t.Fatalf("order %v: %s, %v; want Bo's unreadable subscription", order, got, err)
		}
	}
}

func TestClaudePerUseAfterCreditsRefused(t *testing.T) {
	for _, tc := range []struct {
		name          string
		general, opus float64
		refused       bool
		work          bool
		want          string
		settled       float64
	}{
		{"model limit", 10, 100, true, false, "Lena/console", 100},
		{"general limit", 100, 10, true, false, "Lena/console", 100},
		{"credits still available", 10, 100, false, false, "Lena/default", OnCredits},
		{"held subscription with room", 10, 100, true, true, "Lena/work", 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			added := []string{"Lena/console"}
			if tc.work {
				added = append(added, "Lena/work")
			}
			w := newLoginWorld(t, added...)
			first := w.logins["Lena/default"]
			t.Cleanup(func() { ForgetRunOuts(first.Member, "claude") })
			w.spendCredits(t, "Lena/default")
			if tc.refused {
				NoteRunOut(first, "claude", time.Now())
			}
			usage := figures{"Lena/default": {"": tc.general, "Opus": tc.opus}}
			if tc.work {
				NoteModelRunOut(w.logins["Lena/work"], "opus", nil, time.Now())
				usage["Lena/work"] = map[string]float64{"": 35, "Opus": 20}
			}
			got, refusal := w.launch(t, modelLaunch{
				model: "opus", usage: usage, perUse: []string{"Lena/console"},
				policy: domain.AccountFallback{Order: []domain.MemberID{first.Member}},
				settled: func(measured Measured) {
					if used := measured[first]; used != tc.settled {
						t.Errorf("the default login settled at %v; want %v", used, tc.settled)
					}
				},
			})
			if got != tc.want || refusal != nil {
				t.Fatalf("chose %s, refusal %v; want %s", got, refusal, tc.want)
			}
		})
	}
}

func TestClaudeModelHoldKeepsCreditsBeforePerUse(t *testing.T) {
	const console, work = "Lena/default", "Lena/work"
	for _, tc := range []struct {
		name         string
		requested    string
		windows      map[string]float64
		firstRefused bool
	}{
		{"Console first", console, map[string]float64{"": 100}, false},
		{"subscription requested", work, map[string]float64{"": 100}, false},
		{"subscription requested at the model limit", work, map[string]float64{"": 10, "Opus": 100}, false},
		{"first subscription out of credits", console, map[string]float64{"": 100}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			added := []string{work}
			if tc.firstRefused {
				added = []string{"Lena/first", work}
			}
			w := newLoginWorld(t, added...)
			w.spendCredits(t, added...)
			login := w.logins[work]
			t.Cleanup(func() { ForgetRunOuts(login.Member, "claude") })
			at := time.Now().Add(-time.Minute)
			NoteRunOut(login, "claude", at)
			NoteModelRunOut(login, "opus", nil, at)
			NoteUsage(login, []quota.Provider{{
				Provider: "claude", Status: "ok", CheckedAt: time.Now(),
				Windows: []quota.Window{{ID: "five_hour", UsedPercent: 20}},
			}})
			if _, held := ModelRefusals(login)["opus"]; !held || ranOutRecently(login, "claude", time.Now()) {
				t.Fatal("want only the Opus hold after a general reading with room")
			}
			usage := figures{work: tc.windows}
			if tc.firstRefused {
				NoteRunOut(w.logins["Lena/first"], "claude", at)
				usage["Lena/first"] = map[string]float64{"": 100}
			}
			got, refusal := w.launch(t, modelLaunch{
				model: "opus", requested: tc.requested, usage: usage, perUse: []string{console},
				policy: domain.AccountFallback{Order: []domain.MemberID{login.Member}},
				settled: func(measured Measured) {
					if used := measured[login]; used != OnCredits {
						t.Errorf("work settled at %v; want OnCredits", used)
					}
				},
			})
			if got != work || refusal != nil {
				t.Fatalf("chose %s, refusal %v; want %s on credits", got, refusal, work)
			}
		})
	}
}

func TestClaudeHoldAloneNeverChoosesPerUse(t *testing.T) {
	w := newLoginWorld(t, "Lena/console", "Lena/work")
	first, work := w.logins["Lena/default"], w.logins["Lena/work"]
	t.Cleanup(func() { ForgetRunOuts(first.Member, "claude") })
	launch := modelLaunch{model: "opus", perUse: []string{"Lena/console"}, policy: domain.AccountFallback{Order: []domain.MemberID{first.Member}},
		usage: figures{"Lena/default": {"": 58}, "Lena/work": {"": 35}}}
	NoteModelRunOut(first, "opus", nil, time.Now())
	if got, err := w.launch(t, launch); got != "Lena/work" || err != nil {
		t.Fatalf("a hold should skip first in favor of work: %s, %v", got, err)
	}
	NoteModelRunOut(work, "opus", nil, time.Now())
	for _, start := range []string{"Lena/default", "Lena/console"} {
		launch.requested = start
		if got, err := w.launch(t, launch); got != "Lena/default" || err != nil {
			t.Fatalf("holds alone sent %s to %s, %v", start, got, err)
		}
	}
	launch.usage["Lena/default"]["Opus"] = 100
	if got, err := w.launch(t, launch); got != "Lena/work" || err != nil {
		t.Fatalf("only work still has room: %s, %v", got, err)
	}
	launch.usage["Lena/work"]["Opus"] = 100
	if got, err := w.launch(t, launch); got != "Lena/console" || err != nil {
		t.Fatalf("confirmed exhaustion should permit Console: %s, %v", got, err)
	}
}

func TestClaudeModelRefusalSurvivesFreshGeneralUsage(t *testing.T) {
	w := newLoginWorld(t, "Lena/work")
	first := w.logins["Lena/default"]
	t.Cleanup(func() { ForgetRunOuts(first.Member, "claude") })
	at := time.Now()
	p := quota.Provider{Provider: "claude", Status: "ok", CheckedAt: at, Windows: []quota.Window{
		{ID: "five_hour", UsedPercent: 20}, {ID: "seven_day", UsedPercent: 58},
	}}
	NoteModelRunOut(first, "sonnet", []quota.Provider{p}, at)
	p.CheckedAt = at.Add(time.Minute)
	NoteUsage(first, []quota.Provider{p})
	if hold := ModelRefusals(first)["sonnet"]; hold.KnownReset || !hold.Until.Equal(at.Add(runOutFor)) {
		t.Fatalf("Sonnet refusal after fresh general usage = %+v, want the original 30-minute hold", hold)
	}
	launch := modelLaunch{model: "sonnet", usage: figures{"Lena/default": {"": 20}, "Lena/work": {"": 30}}}
	if got, err := w.launch(t, launch); got != "Lena/work" || err != nil {
		t.Fatalf("Sonnet chose %s, %v; want Lena/work", got, err)
	}
	p.CheckedAt = at.Add(2 * time.Minute)
	p.Windows = append(p.Windows, quota.Window{ID: "seven_day_sonnet", Model: "Sonnet", UsedPercent: 94})
	NoteUsage(first, []quota.Provider{p})
	if holds := ModelRefusals(first); len(holds) != 0 {
		t.Fatalf("fresh room for Sonnet kept %v", holds)
	}
}

func TestClaudeFreshRoomReleasesOnlyRelevantHolds(t *testing.T) {
	a := domain.AccountOf("test-fresh")
	t.Cleanup(func() { ForgetRunOuts(a.Member, "claude") })
	at := time.Now()
	reset := at.Add(96 * time.Hour)
	p := quota.Provider{Provider: "claude", Status: "ok", CheckedAt: at, Windows: []quota.Window{{ID: "five_hour", UsedPercent: 10}, {Model: "Fable", UsedPercent: 100, ResetsAt: &reset}}}
	NoteModelRunOut(a, "fable", []quota.Provider{p}, at)
	NoteModelRunOut(a, "opus", nil, at)
	p.CheckedAt = at.Add(time.Minute)
	NoteUsage(a, []quota.Provider{p})
	if holds := ModelRefusals(a); len(holds) != 2 {
		t.Fatalf("no Opus figure and Fable at its limit: want both holds, got %v", holds)
	}
	p.CheckedAt = at.Add(2 * time.Minute)
	p.Windows = append(p.Windows, quota.Window{Model: "Opus", UsedPercent: 10})
	NoteUsage(a, []quota.Provider{p})
	if holds := ModelRefusals(a); len(holds) != 1 || !holds["fable"].KnownReset {
		t.Fatalf("fresh room for Opus: %v", holds)
	}
	p.Windows[1].UsedPercent = 3
	p.Status = "stale"
	NoteUsage(a, []quota.Provider{p})
	if len(ModelRefusals(a)) != 1 {
		t.Fatal("stale room released a hold")
	}
	p.Status = "ok"
	NoteUsage(a, []quota.Provider{p})
	if len(ModelRefusals(a)) != 0 {
		t.Fatal("fresh room kept the model hold")
	}
}
