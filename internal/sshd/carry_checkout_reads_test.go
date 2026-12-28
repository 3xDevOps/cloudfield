package sshd

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// carriedKeptFamily is a carried parent session of Ada's, whose
// subsessions and later sessions are Bob's.
func carriedKeptFamily(t *testing.T) (*liftEnv, keptFamily) {
	t.Helper()
	c := newLiftEnv(t)
	f := keptFamily{testEnv: c.testEnv, t: t}
	f.parent = f.session("quokka-lead")
	if err := c.store.CreateRun(t.Context(), f.parent); err != nil {
		t.Fatal(err)
	}
	f.named(f.parent)
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{f.parent.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, c.member = addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	return c, f
}

// named gives run the title and branch its agent chose.
func (f keptFamily) named(run *domain.Run) {
	f.t.Helper()
	if err := f.db.SetRunTitle(f.t.Context(), run.ID, run.Task+"-title"); err != nil {
		f.t.Fatal(err)
	}
	if err := f.db.SetRunBranch(f.t.Context(), run.ID, run.Branch, domain.BranchByAgent); err != nil {
		f.t.Fatal(err)
	}
}

// handOver hands the parent to f's member.
func (f keptFamily) handOver() {
	f.t.Helper()
	if err := f.db.TransferRun(f.t.Context(), f.parent.ID, f.member.ID); err != nil {
		f.t.Fatal(err)
	}
}

// assistantItems are the items member's Assistant lists, by session, and
// their JSON.
func assistantItems(t *testing.T, e *testEnv, member domain.MemberID) (map[domain.RunID]protocol.AttentionItem, string) {
	t.Helper()
	raw, perr := e.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`))
	if perr != nil {
		t.Fatalf("attention.list: %v", perr)
	}
	var list protocol.AttentionListResult
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	items := map[domain.RunID]protocol.AttentionItem{}
	for _, it := range list.Items {
		items[domain.RunID(it.RunID)] = it
	}
	return items, string(raw)
}

func assistantRun(t *testing.T, e *testEnv, member domain.MemberID, run domain.RunID) protocol.Run {
	t.Helper()
	params, _ := json.Marshal(protocol.RunIDParams{RunID: string(run)})
	raw, perr := e.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodRunGet, params)
	if perr != nil {
		t.Fatalf("run.get: %v", perr)
	}
	var out protocol.RunResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Run
}

// TestARefusedCheckoutItemReadsAsItsSessionRecordDoes: the
// checkout-refused item of a carried session reads, to an Assistant that
// does not read the session, as the line its record's refused checkout
// reads as; the session's owner and their Assistant, and later its new
// owner, read it as written.
func TestARefusedCheckoutItemReadsAsItsSessionRecordDoes(t *testing.T) {
	c, f := carriedKeptFamily(t)
	if err := c.db.SetCheckoutRefused(t.Context(), f.parent.ID, f.parent.ID, time.Now(), "quokka error", "quokka reported"); err != nil {
		t.Fatal(err)
	}
	id, bob := f.parent.ID, c.member.ID
	reads := func(who string, it protocol.AttentionItem) {
		t.Helper()
		if it.Kind != protocol.AttentionKindCheckoutRefused || it.Title != "quokka-lead-title" ||
			it.Reason != "Diff not current: quokka error Reported by the session: quokka reported" {
			t.Errorf("%s reads %+v, want the item as written", who, it)
		}
	}
	ada := f.parent.MemberID
	reads("Ada", attentionItems(t, c.testEnv, ada, protocol.AttentionListParams{})[id])
	own, _ := assistantItems(t, c.testEnv, ada)
	reads("Ada's Assistant", own[id])

	f.handOver()
	reads("Bob", f.items()[id])
	items, raw := assistantItems(t, c.testEnv, bob)
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	if it := items[id]; it.Kind != protocol.AttentionKindCheckoutRefused || it.Title != fmt.Sprintf(carry.HiddenTitle, "Ada") || it.Reason != line {
		t.Errorf("Bob's Assistant reads %+v, want the carried title and the line", it)
	}
	if strings.Contains(raw, "quokka") {
		t.Errorf("Bob's Assistant's attention.list = %s, want the line in place of the session's text", raw)
	}
	if got := assistantRun(t, c.testEnv, bob, id).CheckoutRefused; got == nil || got.Error != items[id].Reason || got.Reported != items[id].Reason {
		t.Errorf("Bob's Assistant reads the record's refused checkout %+v, want the item's reason %q", got, items[id].Reason)
	}
}

func TestCheckoutItemsOfAnOrdinarySessionReadAsWritten(t *testing.T) {
	c, f := carriedKeptFamily(t)
	f.parent = f.session("lead")
	refused := f.session("refused")
	for _, run := range []*domain.Run{f.parent, refused} {
		if err := c.store.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
	}
	f.child("first")
	f.end(f.parent)
	f.keep(f.parent)
	if err := c.db.SetCheckoutRefused(t.Context(), refused.ID, refused.ID, time.Now(), "an object is cut short", "git fsck: missing blob"); err != nil {
		t.Fatal(err)
	}
	person := f.items()
	agent, _ := assistantItems(t, c.testEnv, c.member.ID)
	if !reflect.DeepEqual(agent, person) {
		t.Errorf("Bob's Assistant reads %+v, want what Bob reads: %+v", agent, person)
	}
	if len(person) != 1 || person[refused.ID].Kind != protocol.AttentionKindCheckoutRefused {
		t.Fatalf("listed %+v, want only the live refusal", person)
	}
}
