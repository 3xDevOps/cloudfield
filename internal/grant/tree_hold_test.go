package grant

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestATreeItsOwnerTookOverOrSetToAskFirstAnswersNothingAlone: on a tree
// its owner took over or set to ask first, the Assistant answers nothing
// alone, whatever wrote the grant: a turn's answer makes a card that says
// why, and a call with no turn and a turn the Assistant started on its own
// pass nothing either. A carried tree passes what the grant passes.
func TestATreeItsOwnerTookOverOrSetToAskFirstAnswersNothingAlone(t *testing.T) {
	t.Parallel()
	held := map[string]string{
		store.CarriedCarried:   "",
		store.CarriedAskFirst:  "This one is yours: this session is set to ask you first.",
		store.CarriedTakenOver: "This one is yours: you took this session over.",
	}
	for _, level := range []bool{true, false} {
		for _, state := range []string{store.CarriedCarried, store.CarriedAskFirst, store.CarriedTakenOver} {
			for _, door := range []string{"turn", "unattended", "wake"} {
				name := "capabilities/" + state + "/" + door
				if level {
					name = "level/" + state + "/" + door
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					tree := &store.CarriedTree{MemberID: "m1", RootRunID: "run-1", WorkspaceID: "ws-1", State: state, Version: 1}
					grantOf := func(f *fakeStore) {
						if level {
							levelGrant(f)
						}
						f.tree = tree
					}
					pass := func(store.GrantCapability) (carry.Condition, bool) {
						return judge{verdict: carry.Verdict{Kind: carry.VerdictPass}, calls: &[]carry.Call{}}, true
					}
					switch door {
					case "turn":
						f := covered()
						grantOf(f)
						d := decider(f)
						d.Carried, d.Conditions = true, pass
						got, err := d.Decide(t.Context(), Call{Origin: Origin{Name: "phone", Running: true}, Member: "m1",
							Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(answer), Confirmed: true})
						want := CardOnly
						if state == store.CarriedCarried {
							want = Pass
						}
						if err != nil || got.Kind != want || got.NotAlone != held[state] {
							t.Fatalf("Decide = %+v, %v; want %v with %q", got, err, want, held[state])
						}
					case "unattended":
						f := covered()
						grantOf(f)
						f.engaged = true
						d := decider(f)
						d.Carried, d.Conditions = true, pass
						got, err := d.Decide(t.Context(), Call{Origin: Origin{Name: "phone"}, Member: "m1",
							Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(answer), Confirmed: true})
						if err != nil || got.Kind != Park {
							t.Fatalf("Decide = %+v, %v; want Park", got, err)
						}
					case "wake":
						w := wakeSetup()
						grantOf(w.store.fakeStore)
						w.doors.Decider.Carried, w.doors.Decider.Conditions = true, pass
						w.wantRecorded(t, wakeCall(protocol.MethodQuestionAnswer, answer), "question:q-1")
					}
				})
			}
		}
	}
}

// TestATreeRowIsReadOnlyWithTheOptionOnAndInTheCarryScope: with the option
// off, or for a session in no carried tree, the decision reads no tree
// row; a row that cannot be read makes a card and names the read's error.
func TestATreeRowIsReadOnlyWithTheOptionOnAndInTheCarryScope(t *testing.T) {
	t.Parallel()
	call := Call{Origin: Origin{Name: "phone", Running: true}, Member: "m1", Method: protocol.MethodQuestionAnswer,
		Params: json.RawMessage(answer), Confirmed: true}
	for _, tc := range []struct {
		name    string
		on      bool
		tree    *store.CarriedTree
		treeErr error
		want    Kind
	}{
		{"option off", false, &store.CarriedTree{State: store.CarriedTakenOver}, nil, Pass},
		{"in no carried tree", true, nil, nil, Pass},
		{"row unreadable", true, nil, errors.New("database is locked"), CardOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := covered()
			f.tree, f.treeErr = tc.tree, tc.treeErr
			d := decider(f)
			d.Carried = tc.on
			got, err := d.Decide(t.Context(), call)
			if got.Kind != tc.want || (tc.treeErr != nil) != (err != nil) {
				t.Fatalf("Decide = %+v, %v; want %v", got, err, tc.want)
			}
			if tc.treeErr != nil && (got.NotAlone != "I couldn't check this: a fact it depends on could not be read." || !errors.Is(err, tc.treeErr)) {
				t.Fatalf("Decide = %+v, %v; want the read card and the read's error", got, err)
			}
			if tc.treeErr == nil && f.treeReads != 0 {
				t.Fatalf("tree rows read = %d; want none", f.treeReads)
			}
		})
	}
}
