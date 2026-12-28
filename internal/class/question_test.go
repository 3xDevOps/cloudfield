package class

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const (
	me       domain.MemberID = "member-ada"
	teammate domain.MemberID = "member-bo"
)

func plainQuestion() QuestionFacts {
	return QuestionFacts{Run: "run-1", Source: "ask", Version: 1, HasOptions: true, Default: "a"}
}

func ownRun() RunFacts { return RunFacts{ID: "run-1", Workspace: "ws-1", Owner: me} }

func codes(v Verdict) []reason.Reason {
	var out []reason.Reason
	for _, r := range v.Reasons {
		out = append(out, r.Code)
	}
	return out
}

func TestOfQuestionTable(t *testing.T) {
	type fact struct {
		name       string
		set        func(*QuestionFacts)
		class      Class
		personOnly bool
		code       reason.Reason
	}
	facts := []fact{
		{"in person", func(q *QuestionFacts) { q.InPerson = true }, Authority, true, reason.InPerson},
		{"pictures", func(q *QuestionFacts) { q.HasPictures = true }, Plain, true, reason.Pictures},
		{"group", func(q *QuestionFacts) { q.Grouped = true }, Plain, true, reason.Group},
		{"version 2", func(q *QuestionFacts) { q.Version = 2 }, Plain, true, reason.LaterVersion},
		{"no options", func(q *QuestionFacts) { q.HasOptions = false }, Irreversible, false, reason.NoOptions},
		{"touches users", func(q *QuestionFacts) { q.Touches = append(q.Touches, TouchUsers) }, Outward, false, reason.TouchesUsers},
		{"touches irreversible", func(q *QuestionFacts) { q.Touches = append(q.Touches, TouchIrreversible) }, Irreversible, false, reason.TouchesIrreversible},
		{"touches spend", func(q *QuestionFacts) { q.Touches = append(q.Touches, TouchSpend) }, Spend, false, reason.TouchesSpend},
		{"touches teammate", func(q *QuestionFacts) { q.Touches = append(q.Touches, TouchTeammate) }, Teammate, false, reason.TouchesTeammate},
	}
	if v := OfQuestion(plainQuestion()); v.Kind() != Carried || len(v.Reasons) != 0 {
		t.Fatalf("plain question = %+v", v)
	}
	for i, a := range facts {
		for _, b := range facts[i:] {
			q := plainQuestion()
			a.set(&q)
			b.set(&q)
			v := OfQuestion(q)
			wantSet := Set(0).Add(a.class).Add(b.class)
			if v.Set != wantSet || v.PersonOnly != (a.personOnly || b.personOnly) || v.Restricted {
				t.Fatalf("%s + %s = %+v, want set %d person-only %v", a.name, b.name, v, wantSet, a.personOnly || b.personOnly)
			}
			got := codes(v)
			if !slices.Contains(got, a.code) || !slices.Contains(got, b.code) {
				t.Fatalf("%s + %s reasons = %v", a.name, b.name, got)
			}
		}
	}
}

// Every flag and fact only makes a question stricter: adding one never
// removes a class or the person-only mark, and never lets it pass alone.
func TestQuestionClassOnlyRaises(t *testing.T) {
	const n = 14
	type in struct {
		q QuestionFacts
		t RunFacts
		r Reading
		c CarryFacts
	}
	build := func(bits int) in {
		x := in{q: plainQuestion(), t: ownRun(), c: CarryFacts{Carried: true, Confined: true}}
		on := func(i int) bool { return bits&(1<<i) != 0 }
		x.q.InPerson, x.q.HasPictures, x.q.Grouped = on(0), on(1), on(2)
		if on(3) {
			x.q.Version = 2
		}
		x.q.HasOptions = !on(4)
		x.r.Bring = on(5)
		x.c.Confined = !on(6)
		for i, touch := range []Touch{TouchUsers, TouchIrreversible, TouchSpend, TouchTeammate} {
			if on(7 + i) {
				x.q.Touches = append(x.q.Touches, touch)
			}
		}
		if on(11) {
			x.t.Owner = teammate
		}
		if on(12) {
			x.t.Controller = teammate
		}
		x.t.AdoptionNeeded = on(13)
		return x
	}
	eval := func(x in) (Verdict, bool) {
		v := QuestionClass(OfQuestion(x.q), x.t, me, x.r)
		ok, _ := Alone(v, x.c, x.q, AnswerFacts{Kind: AnswerQuestion, Option: "a"})
		return v, ok
	}
	for bits := range 1 << n {
		v, alone := eval(build(bits))
		for i := range n {
			if bits&(1<<i) != 0 {
				continue
			}
			w, wAlone := eval(build(bits | 1<<i))
			if w.Set&v.Set != v.Set || (v.PersonOnly && !w.PersonOnly) || (wAlone && !alone) {
				t.Fatalf("adding fact %d to %b: %+v (alone %v) became %+v (alone %v)", i, bits, v, alone, w, wAlone)
			}
		}
	}
}

func TestMissingFlagNeverAnswersAlone(t *testing.T) {
	carried := CarryFacts{Carried: true, Confined: true}
	cases := []struct {
		name   string
		q      func(*QuestionFacts)
		t      func(*RunFacts)
		c      CarryFacts
		option string
		code   reason.Reason
	}{
		{"in person", func(q *QuestionFacts) { q.InPerson = true }, nil, carried, "a", reason.InPerson},
		{"pictures", func(q *QuestionFacts) { q.HasPictures = true }, nil, carried, "a", reason.Pictures},
		{"group", func(q *QuestionFacts) { q.Grouped = true }, nil, carried, "a", reason.Group},
		{"later version", func(q *QuestionFacts) { q.Version = 3 }, nil, carried, "a", reason.LaterVersion},
		{"not carried", nil, nil, CarryFacts{}, "a", reason.NotCarried},
		{"another member's session", nil, func(r *RunFacts) { r.Owner = teammate }, carried, "a", reason.TeammateSession},
		{"another member controls", nil, func(r *RunFacts) { r.Controller = teammate }, carried, "a", reason.TeammateControl},
		{"not adopted", nil, func(r *RunFacts) { r.AdoptionNeeded = true }, carried, "a", reason.NotAdopted},
		{"unconfined, not the default", nil, nil, CarryFacts{Carried: true}, "b", reason.FallbackDefault},
	}
	for _, tc := range cases {
		q, run := plainQuestion(), ownRun()
		if tc.q != nil {
			tc.q(&q)
		}
		if tc.t != nil {
			tc.t(&run)
		}
		v := QuestionClass(OfQuestion(q), run, me, Reading{})
		ok, why := Alone(v, tc.c, q, AnswerFacts{Kind: AnswerQuestion, Option: tc.option})
		if ok || why.Code != tc.code {
			t.Errorf("%s: Alone = %v, %v; want false, %s", tc.name, ok, why, tc.code)
		}
	}
	q := plainQuestion()
	if ok, why := Alone(QuestionClass(OfQuestion(q), ownRun(), me, Reading{}), carried, q, AnswerFacts{Kind: AnswerQuestion, Option: "b"}); !ok {
		t.Fatalf("plain question on a confined carried session: %v", why)
	}
}

func TestFallbackPassesOnlyTheNamedDefaultOnPlain(t *testing.T) {
	fallback := CarryFacts{Carried: true}
	plain := plainQuestion()
	v := QuestionClass(OfQuestion(plain), ownRun(), me, Reading{})
	if ok, why := Alone(v, fallback, plain, AnswerFacts{Kind: AnswerQuestion, Option: "a"}); !ok {
		t.Fatalf("the named default was refused: %v", why)
	}
	if !Answerable(fallback, plain, AnswerQuestion, []Offer{{"a", v}, {"b", v}}) {
		t.Fatal("a plain question with a default is not answerable in the fallback")
	}
	if ok, why := Alone(v, fallback, plain, AnswerFacts{Kind: AnswerQuestion, Option: "b"}); ok || why.Code != reason.FallbackDefault {
		t.Fatalf("another option: %v, %v", ok, why)
	}
	noDefault := plain
	noDefault.Default = ""
	if ok, _ := Alone(v, fallback, noDefault, AnswerFacts{Kind: AnswerQuestion}); ok || Answerable(fallback, noDefault, AnswerQuestion, []Offer{{"a", v}, {"b", v}}) {
		t.Fatal("a question with no default passed in the fallback")
	}
	spend := plain
	spend.Touches = []Touch{TouchSpend}
	sv := QuestionClass(OfQuestion(spend), ownRun(), me, Reading{})
	if ok, why := Alone(sv, fallback, spend, AnswerFacts{Kind: AnswerQuestion, Option: "a"}); ok || why.Code != reason.TouchesSpend {
		t.Fatalf("a spend question's default: %v, %v", ok, why)
	}
	bring := QuestionClass(OfQuestion(plain), ownRun(), me, Reading{Bring: true, Why: "the plan changed"})
	if ok, why := Alone(bring, fallback, plain, AnswerFacts{Kind: AnswerQuestion, Option: "a"}); ok || why.Code != reason.AssistantBring || why.Detail != "the plan changed" {
		t.Fatalf("a brought question's default: %v, %v", ok, why)
	}
}

func TestFallbackPassesNoPermission(t *testing.T) {
	p := PermissionFacts{Run: ownRun(), RequestID: "req-1", Kind: RequestPermission, ToolKind: "edit", OptionKinds: map[string]string{"y": "allow_once", "n": "reject_once"}}
	for _, opt := range []string{"y", "n"} {
		v := PermissionClass(p, me, opt, Reading{})
		if v.Kind() != Carried {
			t.Fatalf("%s: %+v", opt, v)
		}
		if ok, why := Alone(v, CarryFacts{Carried: true}, QuestionFacts{Default: opt}, AnswerFacts{Kind: AnswerPermission, Option: opt}); ok || why.Code != reason.FallbackDefault {
			t.Fatalf("%s in the fallback: %v, %v", opt, ok, why)
		}
		if ok, _ := Alone(v, CarryFacts{Carried: true, Confined: true}, QuestionFacts{}, AnswerFacts{Kind: AnswerPermission, Option: opt}); !ok {
			t.Fatalf("%s on a confined session was refused", opt)
		}
	}
	offers := func(p PermissionFacts, opts ...string) []Offer {
		var out []Offer
		for _, o := range opts {
			out = append(out, Offer{o, PermissionClass(p, me, o, Reading{})})
		}
		return out
	}
	confined := CarryFacts{Carried: true, Confined: true}
	if Answerable(CarryFacts{Carried: true}, QuestionFacts{}, AnswerPermission, offers(p, "y", "n")) {
		t.Fatal("a permission is answerable in the fallback")
	}
	if !Answerable(confined, QuestionFacts{}, AnswerPermission, offers(p, "y", "n")) {
		t.Fatal("a plain permission is not answerable on a confined session")
	}
	lasting := p
	lasting.OptionKinds = map[string]string{"Y": "allow_always", "N": "reject_always"}
	if Answerable(confined, QuestionFacts{}, AnswerPermission, offers(lasting, "Y", "N")) {
		t.Fatal("a request offering only lasting options is answerable")
	}
	del := p
	del.ToolKind = "delete"
	if !Answerable(confined, QuestionFacts{}, AnswerPermission, offers(del, "y", "n")) {
		t.Fatal("a delete with reject once offered is not answerable")
	}
	if Answerable(confined, QuestionFacts{}, AnswerPermission, offers(del, "y")) {
		t.Fatal("a delete offering only allow is answerable")
	}
	for _, kind := range []string{"", "answer"} {
		if ok, why := Alone(Verdict{}, confined, QuestionFacts{}, AnswerFacts{Kind: kind}); ok || why.Code != reason.FactsUnreadable {
			t.Fatalf("answer kind %q: %v, %v", kind, ok, why)
		}
		if Answerable(confined, QuestionFacts{}, kind, []Offer{{"y", Verdict{}}}) {
			t.Fatalf("answer kind %q is answerable", kind)
		}
	}
	if Answerable(confined, QuestionFacts{}, AnswerQuestion, nil) {
		t.Fatal("an item with no options is answerable")
	}
}

func TestControllerRaisesToTeammate(t *testing.T) {
	for _, tc := range []struct {
		controller domain.MemberID
		raised     bool
	}{{"", false}, {me, false}, {teammate, true}} {
		run := ownRun()
		run.Controller = tc.controller
		q := QuestionClass(OfQuestion(plainQuestion()), run, me, Reading{})
		p := PermissionClass(PermissionFacts{Run: run, Kind: RequestPermission, ToolKind: "edit", OptionKinds: map[string]string{"y": "allow_once"}}, me, "y", Reading{})
		for name, v := range map[string]Verdict{"question": q, "permission": p} {
			got := v.Set.Has(Teammate) && v.Kind() == KindFloor && slices.Contains(codes(v), reason.TeammateControl)
			if got != tc.raised {
				t.Errorf("%s with controller %q: %+v", name, tc.controller, v)
			}
			if tc.raised && v.Reasons[0].Detail != string(teammate) {
				t.Errorf("%s: reason detail %q", name, v.Reasons[0].Detail)
			}
		}
	}
}

func TestParseTouchesRefusesUnknown(t *testing.T) {
	got, err := ParseTouches([]string{"spend", "users", "spend", "teammate", "irreversible"})
	if err != nil || !slices.Equal(got, []Touch{TouchSpend, TouchUsers, TouchTeammate, TouchIrreversible}) {
		t.Fatalf("ParseTouches = %v, %v", got, err)
	}
	_, err = ParseTouches([]string{"users", "spends"})
	if err == nil || err.Error() != `touches must be users, irreversible, spend or teammate; "spends" is none of them` {
		t.Fatalf("ParseTouches(spends) error = %v", err)
	}
	if got, err := ParseTouches(nil); err != nil || got != nil {
		t.Fatalf("ParseTouches(nil) = %v, %v", got, err)
	}
}
