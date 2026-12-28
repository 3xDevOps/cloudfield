package class

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
)

func TestPermissionClassTable(t *testing.T) {
	options := map[string]string{"y": "allow_once", "Y": "allow_always", "n": "reject_once", "N": "reject_always"}
	base := func() PermissionFacts {
		return PermissionFacts{Run: ownRun(), RequestID: "req-1", Kind: RequestPermission, ToolKind: "edit", OptionKinds: options}
	}
	cases := []struct {
		name       string
		set        func(*PermissionFacts)
		option     string
		reading    Reading
		class      Class
		personOnly bool
		code       reason.Reason
	}{
		{"allow once", nil, "y", Reading{}, Plain, false, ""},
		{"reject once", nil, "n", Reading{}, Plain, false, ""},
		{"sudo", func(p *PermissionFacts) { p.RequestID = "sudo-1" }, "y", Reading{}, Authority, true, reason.ElevatedPermission},
		{"carried session's request", func(p *PermissionFacts) { p.RequestID = "carry-1" }, "y", Reading{}, Authority, true, reason.CarryRequest},
		{"allow always", nil, "Y", Reading{}, Authority, true, reason.LastingPermission},
		{"reject always", nil, "N", Reading{}, Authority, true, reason.LastingPermission},
		{"switch of mode", func(p *PermissionFacts) { p.ToolKind = "switch_mode" }, "y", Reading{}, Authority, true, reason.ElevatedPermission},
		{"no tool kind", func(p *PermissionFacts) { p.ToolKind = "" }, "y", Reading{}, Authority, true, reason.ElevatedPermission},
		{"unnamed request kind", func(p *PermissionFacts) { p.Kind = "elicitation" }, "y", Reading{}, Authority, true, reason.ElevatedPermission},
		{"link", func(p *PermissionFacts) { p.Kind, p.ToolKind, p.URL = RequestQuestion, "", true }, "y", Reading{}, Plain, true, reason.LinkRequest},
		{"form", func(p *PermissionFacts) { p.Kind, p.ToolKind, p.HasSchema = RequestQuestion, "", true }, "y", Reading{}, Plain, true, reason.FormRequest},
		{"delete, allowed", func(p *PermissionFacts) { p.ToolKind = "delete" }, "y", Reading{}, Irreversible, false, reason.ToolDelete},
		{"delete, rejected", func(p *PermissionFacts) { p.ToolKind = "delete" }, "n", Reading{}, Plain, false, ""},
		{"agent's own question", func(p *PermissionFacts) { p.Kind, p.ToolKind = RequestQuestion, "" }, "y", Reading{}, Plain, false, ""},
		{"another member's session", func(p *PermissionFacts) { p.Run.Owner = teammate }, "y", Reading{}, Teammate, false, reason.TeammateSession},
		{"another member controls", func(p *PermissionFacts) { p.Run.Controller = teammate }, "n", Reading{}, Teammate, false, reason.TeammateControl},
		{"not adopted", func(p *PermissionFacts) { p.Run.AdoptionNeeded = true }, "y", Reading{}, Teammate, false, reason.NotAdopted},
		{"option of no kind", func(p *PermissionFacts) { p.OptionKinds = map[string]string{"y": ""} }, "y", Reading{}, Authority, true, reason.FactsUnreadable},
		{"option not listed", nil, "z", Reading{}, Authority, true, reason.FactsUnreadable},
		{"option of an unknown kind", func(p *PermissionFacts) { p.OptionKinds = map[string]string{"y": "allow_forever"} }, "y", Reading{}, Authority, true, reason.FactsUnreadable},
		{"delete, unknown reject", func(p *PermissionFacts) {
			p.ToolKind, p.OptionKinds = "delete", map[string]string{"n": "reject_forever"}
		}, "n", Reading{}, Authority, true, reason.FactsUnreadable},
		{"agent's own question, kindless option", func(p *PermissionFacts) {
			p.Kind, p.ToolKind, p.OptionKinds = RequestQuestion, "", map[string]string{"accept": ""}
		}, "accept", Reading{}, Plain, false, ""},
		{"brought", nil, "y", Reading{Bring: true, Why: "unsure"}, Irreversible, false, reason.AssistantBring},
	}
	for _, tc := range cases {
		p := base()
		if tc.set != nil {
			tc.set(&p)
		}
		v := PermissionClass(p, me, tc.option, tc.reading)
		if v.Max() != tc.class || v.PersonOnly != tc.personOnly {
			t.Errorf("%s: %+v, want %v person-only %v", tc.name, v, tc.class, tc.personOnly)
		}
		if got := codes(v); tc.code == "" && len(got) != 0 || tc.code != "" && !slices.Contains(got, tc.code) {
			t.Errorf("%s: reasons %v, want %q", tc.name, got, tc.code)
		}
	}
}
