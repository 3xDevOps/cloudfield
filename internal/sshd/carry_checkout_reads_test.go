package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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

// TestAKeptCheckoutItemReadsAsItsSessionRecordDoes: the checkout-kept item
// of a carried session reads, to an Assistant that does not read the
// session, as the line its record's unpublished branch reads as; the
// session's owner and their Assistant, and later its new owner, read it as
// written.
func TestAKeptCheckoutItemReadsAsItsSessionRecordDoes(t *testing.T) {
	c, f := carriedKeptFamily(t)
	f.end(f.parent)
	f.keep(f.parent)
	id, bob := f.parent.ID, c.member.ID
	const written = "Checkout kept for branch cloudfield/quokka-lead: a stash holds work"
	reads := func(who string, it protocol.AttentionItem) {
		t.Helper()
		if it.Kind != protocol.AttentionKindCheckoutKept || it.Title != "quokka-lead-title" || it.Reason != written {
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
	if it := items[id]; it.Kind != protocol.AttentionKindCheckoutKept || it.Title != fmt.Sprintf(carry.HiddenTitle, "Ada") || it.Reason != line {
		t.Errorf("Bob's Assistant reads %+v, want the carried title and the line", it)
	}
	if strings.Contains(raw, "quokka") || strings.Contains(raw, "a stash holds work") {
		t.Errorf("Bob's Assistant's attention.list = %s, want the line in place of the session's text", raw)
	}
	if got := assistantRun(t, c.testEnv, bob, id).PublishRefusals; len(got) != 1 || got[0].Error != items[id].Reason || got[0].Note != items[id].Reason {
		t.Errorf("Bob's Assistant reads the record's unpublished branch %+v, want the item's reason %q", got, items[id].Reason)
	}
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

// TestGroupedKeptCheckoutsReadAsTheirSessionRecordsDo: each entry of an
// ended parent's checkout-kept item reads, to an Assistant that does not
// read the entry's session, as that session's record does: the carried
// title, the line, and a branch only where a person typed it at launch.
// The count the server wrote stays; a person reads every entry as written.
func TestGroupedKeptCheckoutsReadAsTheirSessionRecordsDo(t *testing.T) {
	c, f := carriedKeptFamily(t)
	first, typed := f.child("quokka-first"), f.child("typed")
	for _, run := range []*domain.Run{first, typed} {
		f.named(run)
		c.carried(t, run.ID, true, "")
	}
	if err := c.db.SetRunBranch(t.Context(), typed.ID, typed.Branch, domain.BranchLaunch); err != nil {
		t.Fatal(err)
	}
	f.end(f.parent)
	f.handOver()
	id, bob := f.parent.ID, c.member.ID
	line, title := fmt.Sprintf(carry.HiddenLine, "Ada"), fmt.Sprintf(carry.HiddenTitle, "Ada")
	written := []protocol.AttentionKept{
		{RunID: string(first.ID), Title: "quokka-first-title", Branch: "cloudfield/quokka-first", Reason: "a stash holds work"},
		{RunID: string(typed.ID), Title: "typed-title", Branch: "cloudfield/typed", Reason: "a stash holds work"},
	}
	want := []protocol.AttentionKept{
		{RunID: string(first.ID), Title: title, Reason: line},
		{RunID: string(typed.ID), Title: title, Branch: "cloudfield/typed", Reason: line},
	}
	check := func(person, agent string) {
		t.Helper()
		if it := f.items()[id]; it.Reason != person || !slices.Equal(it.Kept, written) {
			t.Errorf("Bob reads %+v, want %q listing %+v", it, person, written)
		}
		items, raw := assistantItems(t, c.testEnv, bob)
		it := items[id]
		if it.Reason != agent || !slices.Equal(it.Kept, want) {
			t.Errorf("Bob's Assistant reads %+v, want %q listing %+v", it, agent, want)
		}
		if strings.Contains(raw, "quokka") || strings.Contains(raw, "a stash holds work") {
			t.Errorf("Bob's Assistant's attention.list = %s, want the line in place of the sessions' text", raw)
		}
		for _, k := range it.Kept {
			record := assistantRun(t, c.testEnv, bob, domain.RunID(k.RunID))
			if got := record.PublishRefusals; record.Title != k.Title || len(got) != 1 || got[0].Branch != k.Branch || got[0].Error != k.Reason {
				t.Errorf("Bob's Assistant reads the record %q with %+v, want the entry %+v", record.Title, got, k)
			}
		}
	}
	check("Checkouts kept for 2 subsessions", "Checkouts kept for 2 subsessions")
	f.keep(f.parent)
	check("Checkout kept for branch cloudfield/quokka-lead: a stash holds work, and for 2 subsessions", line)
}

// TestCheckoutItemsOfAnOrdinarySessionReadAsWritten: while another session
// is carried, an Assistant reads the checkout items of its member's
// ordinary sessions as the member does, and an entry by its own session,
// not by the item's.
func TestCheckoutItemsOfAnOrdinarySessionReadAsWritten(t *testing.T) {
	c, f := carriedKeptFamily(t)
	carried := f.parent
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
	it := person[f.parent.ID]
	if len(person) != 2 || it.Kind != protocol.AttentionKindCheckoutKept || len(it.Kept) != 1 || person[refused.ID].Kind != protocol.AttentionKindCheckoutRefused {
		t.Fatalf("Bob reads %+v, want a checkout-kept item with one entry and a checkout-refused item", person)
	}

	ordinary := it.Kept[0]
	it.Kept = []protocol.AttentionKept{ordinary, {RunID: string(carried.ID), Title: "quokka-lead-title", Repository: "docs", Branch: carried.Branch, Reason: "a stash holds work"}}
	reason, items := it.Reason, []protocol.AttentionItem{it}
	if err := c.srv.attentionReads(context.WithValue(t.Context(), assistantCallKey{}, true), c.member.ID, nil, items); err != nil {
		t.Fatal(err)
	}
	want := []protocol.AttentionKept{ordinary, {RunID: string(carried.ID), Title: fmt.Sprintf(carry.HiddenTitle, "Ada"), Repository: "docs", Reason: fmt.Sprintf(carry.HiddenLine, "Ada")}}
	if items[0].Reason != reason || !slices.Equal(items[0].Kept, want) {
		t.Errorf("the item reads %+v, want %q listing %+v", items[0], reason, want)
	}
}

// TestAKeptEntryWhoseSessionIsGoneLeavesTheList: an entry of a
// checkout-kept item whose session is deleted once the item is built is
// left out, and the item, its other entries and the other items read as
// they do beside it.
func TestAKeptEntryWhoseSessionIsGoneLeavesTheList(t *testing.T) {
	c, f := carriedKeptFamily(t)
	gone, sibling := f.child("quokka-gone"), f.child("quokka-sibling")
	for _, run := range []*domain.Run{gone, sibling} {
		f.named(run)
		c.carried(t, run.ID, true, "")
	}
	f.end(f.parent)
	f.handOver()
	other := f.session("other")
	if err := c.store.CreateRun(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	if err := c.db.SetCheckoutRefused(t.Context(), other.ID, other.ID, time.Now(), "an object is cut short", ""); err != nil {
		t.Fatal(err)
	}
	built := f.items()
	group, unrelated := built[f.parent.ID], built[other.ID]
	if len(built) != 2 || group.Kind != protocol.AttentionKindCheckoutKept || len(group.Kept) != 2 || unrelated.Kind != protocol.AttentionKindCheckoutRefused {
		t.Fatalf("items = %+v, want a checkout-kept item with two entries and a checkout-refused item", built)
	}
	if err := c.store.DeleteRun(t.Context(), gone.ID); err != nil {
		t.Fatal(err)
	}
	items := []protocol.AttentionItem{group, unrelated}
	if err := c.srv.attentionReads(context.WithValue(t.Context(), assistantCallKey{}, true), c.member.ID, nil, items); err != nil {
		t.Fatalf("read the items: %v", err)
	}
	title := fmt.Sprintf(carry.HiddenTitle, "Ada")
	want := []protocol.AttentionKept{{RunID: string(sibling.ID), Title: title, Reason: fmt.Sprintf(carry.HiddenLine, "Ada")}}
	if it := items[0]; it.Title != title || it.Reason != "Checkouts kept for 2 subsessions" || !slices.Equal(it.Kept, want) {
		t.Errorf("the item reads %+v, want its title %q and its reason as built, listing %+v", it, title, want)
	}
	if !reflect.DeepEqual(items[1], unrelated) {
		t.Errorf("the other item reads %+v, want %+v", items[1], unrelated)
	}
}

// TestAnEndedItemReadsItsBranchAsItsSessionRecordDoes: the ended item of a
// carried session with unmerged work names, to an Assistant that does not
// read the session, the branch its record gives: none for a name its agent
// chose, and one a person typed at launch. The new owner reads it as
// written.
func TestAnEndedItemReadsItsBranchAsItsSessionRecordDoes(t *testing.T) {
	c := newLiftEnv(t)
	f := keptFamily{testEnv: c.testEnv, t: t}
	ada := c.member.ID
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	for _, tc := range []struct {
		task, reason          string
		status                domain.RunStatus
		source                domain.BranchSource
		person, agent, branch string
	}{
		{"quokka-named", "server restarted", domain.RunInterrupted, domain.BranchByAgent,
			"Ended by a server restart with unmerged work on cloudfield/quokka-named · open it to continue from the branch",
			"Ended by a server restart with unmerged work · open it to continue from the branch", ""},
		{"quokka-failed", "agent exited 2", domain.RunFailed, domain.BranchByAgent,
			"Ended: Agent exited with code 2 with unmerged work on cloudfield/quokka-failed · open it to continue from the branch",
			"Ended: Agent exited with code 2 with unmerged work · open it to continue from the branch", ""},
		{"typed", "server restarted", domain.RunInterrupted, domain.BranchLaunch,
			"Ended by a server restart with unmerged work on cloudfield/typed · open it to continue from the branch",
			"Ended by a server restart with unmerged work on cloudfield/typed · open it to continue from the branch", "cloudfield/typed"},
	} {
		t.Run(tc.task, func(t *testing.T) {
			ctx := t.Context()
			run := f.session(tc.task)
			run.BaseCommit, run.LastCommit, run.BranchSource = "aaaa", "bbbb", tc.source
			if err := c.store.CreateRun(ctx, run); err != nil {
				t.Fatal(err)
			}
			if _, err := c.db.AdoptCarriedTrees(ctx, ada, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
				t.Fatalf("carry the tree: %v", err)
			}
			now := time.Now().UTC()
			if _, err := c.store.UpdateRunStatus(ctx, run.ID, tc.status, tc.reason, "", nil, &now); err != nil {
				t.Fatal(err)
			}
			if err := c.db.TransferRun(ctx, run.ID, bob.ID); err != nil {
				t.Fatal(err)
			}
			if it := attentionItems(t, c.testEnv, bob.ID, protocol.AttentionListParams{})[run.ID]; it.Kind != protocol.AttentionKindEnded || it.Reason != tc.person {
				t.Errorf("Bob reads %+v, want ended %q", it, tc.person)
			}
			items, _ := assistantItems(t, c.testEnv, bob.ID)
			if it := items[run.ID]; it.Kind != protocol.AttentionKindEnded || it.Reason != tc.agent {
				t.Errorf("Bob's Assistant reads %+v, want ended %q", it, tc.agent)
			}
			if got := assistantRun(t, c.testEnv, bob.ID, run.ID).Branch; got != tc.branch {
				t.Errorf("Bob's Assistant reads the record's branch %q, want %q", got, tc.branch)
			}
		})
	}
}
