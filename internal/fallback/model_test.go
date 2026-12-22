package fallback

import (
	"cmp"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// modelUsage answers each login's windows by model, "" being the five-hour
// one; a login without an entry has no readable usage.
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
		provider.Windows = append(provider.Windows, quota.Window{ID: cmp.Or(model, "five_hour"), Model: model, UsedPercent: percent})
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
}

func (w *loginWorld) launch(t *testing.T, l modelLaunch) (string, error) {
	t.Helper()
	usage := modelUsage{}
	for name, used := range l.usage {
		usage[w.logins[name]] = used
	}
	perUse := map[domain.Account]bool{}
	for _, name := range l.perUse {
		perUse[w.logins[name]] = true
	}
	m := &ModelLaunch{
		Model:  l.model,
		PerUse: func(_ context.Context, login domain.Account) (bool, error) { return perUse[login], nil },
		Payer:  func() (string, error) { return l.payer, nil },
	}
	lena, requested := w.ids["Lena"], w.logins[cmp.Or(l.requested, "Lena/default")]
	measured, err := m.MeasureStart(t.Context(), w.db, usage, lena, requested, "claude", l.policy, perUse[requested] && l.payer == "")
	if err != nil {
		t.Fatal(err)
	}
	if l.meanwhile != nil {
		l.meanwhile()
	}
	got, excluded, refusal := m.Select(t.Context(), w.db, measured, lena, requested, "claude", []domain.WorkspaceID{w.ws}, l.policy, l.launchable)
	noneHeld(t, measured)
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

// A login billed per use serves every model, so a launch that asks for one
// with a figure takes it in its place in the order. A ranked account keeps
// it for when no plan usage or credits are left, and any other launch does
// too.
func TestALoginBilledPerUseKeepsItsPlaceForAModel(t *testing.T) {
	console := []string{"Lena/console", "Ada/console"}
	workLeft := figures{"Lena/default": {"": 97}, "Lena/work": {"": 10}, "Bo/default": {"": 97}, "Ada/default": {"": 97}}
	for _, tc := range []struct {
		name   string
		launch modelLaunch
		ranOut string
		want   string
	}{
		{"as the start", modelLaunch{model: "opus", requested: "Lena/console", usage: workLeft}, "", "Lena/console"},
		{"as the start, no model", modelLaunch{requested: "Lena/console", usage: workLeft}, "", "Lena/work"},
		{"as the start, a model without a figure", modelLaunch{model: "haiku", requested: "Lena/console", usage: workLeft}, "", "Lena/work"},
		{"as the start, a figure another login reports", modelLaunch{model: "fable", requested: "Lena/console", usage: figures{"Lena/default": {"": 0, "Fable 5": 100}, "Lena/work": {"": 10}}}, "", "Lena/console"},
		{"as the start, run out", modelLaunch{model: "opus", requested: "Lena/console", usage: workLeft}, "Lena/console", "Lena/work"},
		{"as the start, where a variable pays", modelLaunch{model: "opus", requested: "Lena/console", usage: workLeft, payer: "apiKeyHelper"}, "", "Lena/console"},
		{"as a candidate", modelLaunch{model: "opus", usage: workLeft}, "", "Lena/console"},
		{"as a candidate, no model", modelLaunch{usage: workLeft}, "", "Lena/work"},
		{"as a candidate, run out", modelLaunch{model: "opus", usage: workLeft}, "Lena/console", "Lena/work"},
		{"on an account in the fallback order", modelLaunch{model: "opus", requested: "Bo/default", policy: domain.AccountFallback{Order: []domain.MemberID{"Ada", "Lena"}},
			usage: figures{"Bo/default": {"": 97}, "Ada/default": {"": 97}, "Lena/default": {"": 97}, "Lena/work": {"": 97}}}, "Lena/console", "Ada/console"},
		{"on a ranked account", modelLaunch{model: "opus", usage: figures{"Lena/default": {"": 97}, "Lena/work": {"": 97}, "Ada/default": {"": 97}, "Bo/default": {"": 90}}}, "Lena/console", "Bo/default"},
		{"on a ranked account, nothing else left", modelLaunch{model: "opus", usage: figures{"Lena/default": {"": 97}, "Lena/work": {"": 97}, "Ada/default": {"": 97}, "Bo/default": {"": 97}}}, "Lena/console", "Ada/console"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/console", "Lena/work", "Ada/console")
			for i, name := range tc.launch.policy.Order {
				tc.launch.policy.Order[i] = w.ids[string(name)]
			}
			if tc.ranOut != "" {
				login := w.logins[tc.ranOut]
				NoteRunOut(login, "claude", time.Now())
				t.Cleanup(func() { ForgetRunOuts(login.Member, "claude") })
			}
			tc.launch.perUse = console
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
		refused bool
	}{
		{"every login out of it", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": out})}, nil, nil, true},
		{"one out of it, one used up", modelLaunch{model: "opus", usage: others(figures{"Lena/default": spent, "Lena/work": out})}, nil, nil, true},
		{"a model_scoped figure", modelLaunch{model: "fable", usage: others(figures{"Lena/default": {"": 1, "Fable 5": 100}, "Lena/work": spent})}, nil, nil, true},
		{"used up at a lower limit too", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": out})}, []string{"Lena/default"}, map[string]int{"Lena/default": 60, "Lena/work": 60}, true},
		{"every login used up, no figure", modelLaunch{model: "opus", usage: others(figures{"Lena/default": spent, "Lena/work": spent})}, nil, nil, false},
		{"held back by their owner's limit alone", modelLaunch{model: "opus", usage: others(figures{"Lena/default": {"": 10, "Opus": 70}, "Lena/work": {"": 10, "Opus": 70}})}, nil, map[string]int{"Lena/default": 60, "Lena/work": 60}, false},
		{"another model", modelLaunch{model: "haiku", usage: others(figures{"Lena/default": {"": 97, "Opus": 100}, "Lena/work": out}), launchable: refused}, nil, nil, false},
		{"no model", modelLaunch{usage: others(figures{"Lena/default": {"": 97, "Opus": 100}, "Lena/work": out}), launchable: refused}, nil, nil, false},
		{"one unreadable", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out})}, nil, nil, false},
		{"no fallback", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": out}), policy: domain.AccountFallback{Disabled: true}}, nil, nil, false},
		{"a variable pays", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": out}), payer: "ANTHROPIC_API_KEY signs the agent in"}, nil, nil, false},
		{"usage left on a login that cannot run", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": {"": 5}}), launchable: refused}, nil, nil, true},
		{"usage left on a login that cannot be checked", modelLaunch{model: "opus", usage: others(figures{"Lena/default": out, "Lena/work": {"": 5}}), launchable: failed}, nil, nil, false},
		{"out of it only on a login that cannot run", modelLaunch{model: "opus", usage: others(figures{"Lena/default": spent, "Lena/work": out}), launchable: refused}, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work")
			w.limitUsage(t, tc.limits)
			w.spendCredits(t, tc.credits...)
			_, refusal := w.launch(t, tc.launch)
			var none *NoModelUsageError
			if errors.As(refusal, &none) != tc.refused {
				t.Fatalf("refusal %v; want refused %v", refusal, tc.refused)
			}
			if want := "No login has " + tc.launch.model + " usage left; choose another model"; tc.refused && refusal.Error() != want {
				t.Fatalf("refusal %q; want %q", refusal, want)
			}
		})
	}
}

// The model's figure is held and judged again under the mutex as any other
// reading is.
func TestSelectJudgesAModelsFigureAgain(t *testing.T) {
	for _, tc := range []struct {
		name      string
		credits   bool
		limit     int
		meanwhile func(*testing.T, *loginWorld)
		want      string
		refused   bool
	}{
		{"limit raised above it", false, 60, func(t *testing.T, w *loginWorld) { w.limitUsage(t, map[string]int{"Lena/default": 100}) }, "Lena/default", false},
		{"limit raised to it", false, 60, func(t *testing.T, w *loginWorld) { w.limitUsage(t, map[string]int{"Lena/default": 70}) }, "Lena/default", false},
		{"credits run out", true, 100, func(t *testing.T, w *loginWorld) {
			NoteRunOut(w.logins["Lena/default"], "claude", time.Now())
			t.Cleanup(func() { ForgetRunOuts(w.ids["Lena"], "claude") })
		}, "Lena/default", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLoginWorld(t, "Lena/work")
			w.limitUsage(t, map[string]int{"Lena/default": tc.limit})
			opus := 70.0
			if tc.credits {
				w.spendCredits(t, "Lena/default")
				opus = 100
			}
			spent := map[string]float64{"": 97}
			got, refusal := w.launch(t, modelLaunch{model: "opus", meanwhile: func() { tc.meanwhile(t, w) },
				usage: figures{"Lena/default": {"": 10, "Opus": opus}, "Lena/work": spent, "Ada/default": spent, "Bo/default": spent}})
			if got != tc.want || (refusal != nil) != tc.refused {
				t.Fatalf("chose %s, refusal %v; want %s, refused %v", got, refusal, tc.want, tc.refused)
			}
		})
	}
}
