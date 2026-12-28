package class

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
)

func TestFloorTable(t *testing.T) {
	type want int
	const (
		pass want = iota
		refuseFloor
		refusePerson
	)
	items := []struct {
		name string
		v    Verdict
		// what each actor that is not a person or the default gets, with
		// step 1 on and off: card, then acting alone.
		cardOn, aloneOn, cardOff, aloneOff want
	}{
		{"plain", Verdict{}, pass, pass, pass, pass},
		{"bring", Of(Spend, Reason{Code: reason.TouchesSpend}), pass, pass, pass, pass},
		{"teammate", Of(Teammate, Reason{Code: reason.TeammateControl}), pass, refuseFloor, pass, pass},
		{"authority", Of(Authority, Reason{Code: reason.Method}), pass, refuseFloor, pass, pass},
		{"restricted", Verdict{Set: Set(0).Add(Irreversible), Restricted: true, Reasons: []Reason{{Code: reason.Method}}}, pass, refuseFloor, pass, pass},
		{"facts unreadable", Of(Authority, Reason{Code: reason.FactsUnreadable}), pass, refuseFloor, pass, pass},
		{"in person", only(Authority, Reason{Code: reason.InPerson}), refusePerson, refusePerson, refusePerson, refusePerson},
		{"pictures", only(Plain, Reason{Code: reason.Pictures}), refusePerson, refusePerson, refusePerson, refusePerson},
		{"group", only(Plain, Reason{Code: reason.Group}), refusePerson, refusePerson, refusePerson, refusePerson},
		{"later version", only(Plain, Reason{Code: reason.LaterVersion}), refusePerson, refusePerson, refusePerson, refusePerson},
		{"asked before classes", only(Plain, Reason{Code: reason.Backfill}), refusePerson, refusePerson, refusePerson, refusePerson},
		{"carried session's request", only(Authority, Reason{Code: reason.CarryRequest}), refusePerson, refusePerson, refusePerson, refusePerson},
		{"lasting", only(Authority, Reason{Code: reason.LastingPermission}), refusePerson, refusePerson, refusePerson, refusePerson},
		{"elevated", only(Authority, Reason{Code: reason.ElevatedPermission}), refusePerson, refusePerson, pass, pass},
		{"link", only(Plain, Reason{Code: reason.LinkRequest}), refusePerson, refusePerson, pass, pass},
		{"form", only(Plain, Reason{Code: reason.FormRequest}), refusePerson, refusePerson, pass, pass},
		{"teammate, then pictures", Of(Teammate, Reason{Code: reason.TeammateSession}).Raise(only(Plain, Reason{Code: reason.Pictures})), refusePerson, refusePerson, refusePerson, refusePerson},
	}
	actors := []Actor{ActorPerson, ActorDefault, ActorAssistantCard, ActorAssistantRule, ActorAssistantLevel, ActorConnector}
	for _, it := range items {
		for _, step1 := range []bool{true, false} {
			for _, actor := range actors {
				for _, voucher := range []string{"", VoucherAlways + "member-ada"} {
					w := pass
					switch {
					case actor == ActorPerson && voucher == "", actor == ActorDefault:
					case actor == ActorPerson:
						if c := map[bool]want{true: it.cardOn, false: it.cardOff}[step1]; c == refusePerson {
							w = refusePerson
						}
					case actor == ActorAssistantCard && step1:
						w = it.cardOn
					case actor == ActorAssistantCard:
						w = it.cardOff
					case step1:
						w = it.aloneOn
					default:
						w = it.aloneOff
					}
					r := Floor(actor, voucher, Item{Kind: ItemQuestion, Verdict: it.v, Option: "a"}, step1)
					got := pass
					if r != nil {
						got = refuseFloor
						if r.PersonOnly {
							got = refusePerson
						}
					}
					if got != w {
						t.Errorf("%s, %s, voucher %q, step1 %v: got %d (%+v), want %d", it.name, actor, voucher, step1, got, r, w)
					}
					if r != nil && r.Reason.Code == "" {
						t.Errorf("%s, %s: refusal names no reason", it.name, actor)
					}
				}
			}
		}
	}
	r := Floor(ActorConnector, "", Item{Kind: ItemQuestion, Verdict: Of(Teammate, Reason{Code: reason.TeammateSession}).Raise(only(Plain, Reason{Code: reason.Pictures}))}, true)
	if r == nil || r.Reason.Code != reason.Pictures {
		t.Fatalf("refusal of a person-only item names %+v, want pictures", r)
	}
}

func TestFloorRefusesUnknownActor(t *testing.T) {
	for _, actor := range []Actor{"", "slack", "Person"} {
		for _, step1 := range []bool{true, false} {
			r := Floor(actor, "", Item{Kind: ItemQuestion}, step1)
			if r == nil || r.Reason.Code != reason.UnknownActor || r.Reason.Detail != string(actor) {
				t.Fatalf("Floor(%q, step1 %v) = %+v", actor, step1, r)
			}
		}
	}
}
