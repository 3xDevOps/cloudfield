package memory

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func (f *fixture) recordPack(run *domain.Run, channel string, lines ...store.KnowledgePackLine) *store.KnowledgeDelivery {
	f.t.Helper()
	ctx := context.Background()
	gen, err := f.db.MarkKnowledgeResolve(ctx, run.ID, string(store.KnowledgeLaunch))
	if err != nil {
		f.t.Fatal(err)
	}
	d, err := f.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: run.ID, Member: run.MemberID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: store.KnowledgeLaunch,
		Channel: channel, Attempt: "launch", Body: "the pack", InlineBody: "the pack", Lines: lines})
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func (f *fixture) propose(run *domain.Run, text string) string {
	f.t.Helper()
	raw, err := f.agent(run, protocol.MethodKnowledgePropose, protocol.KnowledgeWriteParams{Type: "rule", Text: text})
	if err != nil {
		f.t.Fatal(err)
	}
	var out protocol.KnowledgeItemResult
	if err = json.Unmarshal(raw, &out); err != nil {
		f.t.Fatal(err)
	}
	return out.Item.ID
}

// A pack is given once its route carried it: never while its write is
// pending or failed, nor while it waits for the session's first message.
// One that message never carried says why, and an open whose route
// reached no agent says so.
func TestKnowledgeDeliveryStatesWhetherThePackReachedTheAgent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	const reason = "the session paused before its first message"
	for _, c := range []struct {
		name, channel, inline string
		event                 store.KnowledgeDeliveryEvent
		write                 error
		pending, wait, given  bool
		notGiven              string
		want, wantReason      string
	}{
		{name: "pending write", channel: "system prompt", pending: true, want: protocol.KnowledgeNotWritten},
		{name: "written", channel: "system prompt", want: protocol.KnowledgeGiven},
		{name: "failed write", channel: "system prompt", write: errors.New("disk full"), want: protocol.KnowledgeWriteFailed},
		{name: "waiting for the first message", channel: "first message", wait: true, want: protocol.KnowledgeFirstMessage},
		{name: "given with the first message", channel: "first message", wait: true, given: true, want: protocol.KnowledgeGiven},
		{name: "not given before the first message", channel: "first message", wait: true, notGiven: reason, want: protocol.KnowledgeNotGiven, wantReason: reason},
		{name: "an open on its route", event: store.KnowledgeOpen, channel: "system prompt", inline: "the pack", want: protocol.KnowledgeGiven},
		{name: "an open that reached no agent", event: store.KnowledgeOpen, channel: "system prompt", want: protocol.KnowledgeNotReached},
	} {
		r := &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.dana.ID, Task: "ship", Harness: "codex",
			Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/" + strings.ReplaceAll(c.name, " ", "-")}
		if err := f.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		event := cmp.Or(c.event, store.KnowledgeLaunch)
		gen, err := f.db.MarkKnowledgeResolve(ctx, r.ID, string(event))
		if err != nil {
			t.Fatal(err)
		}
		d, err := f.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: r.ID, Member: r.MemberID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: event,
			Channel: c.channel, Attempt: "a", Body: "the pack", InlineBody: c.inline, Unreached: event == store.KnowledgeOpen && c.inline == ""})
		if err != nil {
			t.Fatal(err)
		}
		if !c.pending {
			if err = f.db.RecordKnowledgeWrite(ctx, d.ID, c.write); err != nil {
				t.Fatal(err)
			}
		}
		if c.wait {
			if err = f.db.WaitKnowledgeFirstMessage(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
		}
		if c.given || c.notGiven != "" {
			if err = f.db.SettleKnowledgeFirstMessage(ctx, d.ID, c.given, c.notGiven); err != nil {
				t.Fatal(err)
			}
		}
		out, err := f.svc.KnowledgeDelivery(ctx, f.dana.ID, protocol.KnowledgeDeliveryParams{RunID: string(r.ID)})
		if err != nil {
			t.Fatal(err)
		}
		if out.Delivery == nil || out.Delivery.State != c.want || out.Delivery.StateReason != c.wantReason {
			t.Errorf("%s: delivery = %+v; want state %s (%q)", c.name, out.Delivery, c.want, c.wantReason)
		}
	}
}

// Over-budget lines the reader cannot read are counted as unreadable, not
// as over budget, so no reader is told the agent missed an id it got.
func TestKnowledgeDeliveryCountsOverflowOnlyOverReadableLines(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	scoped, err := New(Config{Store: f.db, Bus: f.bus, Log: f.log})
	if err != nil {
		t.Fatal(err)
	}
	lib := &domain.Workspace{Name: "lib", BaseBranch: domain.DefaultBaseBranch}
	if err = f.db.CreateWorkspace(ctx, lib); err != nil {
		t.Fatal(err)
	}
	ola := f.member("Ola", domain.RoleCollaborator)
	for _, g := range []struct {
		ws domain.WorkspaceID
		m  *domain.Member
	}{{f.ws.ID, f.dana}, {f.ws.ID, ola}, {lib.ID, ola}} {
		if err = f.db.GrantWorkspace(ctx, g.ws, g.m.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	twoRepos := f.run(ola, "claude", "two repositories")
	if err = f.db.SetRunRepos(ctx, twoRepos.ID, []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main", BaseCommit: "abc"}}); err != nil {
		t.Fatal(err)
	}
	hidden := f.propose(twoRepos, "Mirror every lib release.")
	writer := f.run(f.dana, "claude", "write")
	indexed, counted := f.propose(writer, "Pin every action to a commit."), f.propose(writer, "Tag every release.")
	given := f.run(f.dana, "claude", "given")
	f.recordPack(given, "system prompt",
		store.KnowledgePackLine{Form: store.KnowledgeFormInline, ItemID: hidden, Version: 1, Block: "authority", Shown: "indexed", Why: "always on for this workspace"},
		store.KnowledgePackLine{Form: store.KnowledgeFormInline, ItemID: indexed, Version: 1, Block: "authority", Shown: "indexed", Why: "always on for this workspace"},
		store.KnowledgePackLine{Form: store.KnowledgeFormInline, ItemID: counted, Version: 1, Block: "authority", Shown: "omitted", Why: "always on for this workspace"},
	)
	out, err := scoped.KnowledgeDelivery(ctx, f.dana.ID, protocol.KnowledgeDeliveryParams{RunID: string(given.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if d := out.Delivery; d == nil || d.Overflow != 2 || d.CountedOnly != 1 || d.Unreadable != 1 || len(d.Lines) != 2 {
		t.Fatalf("delivery = %+v; want 2 over budget, 1 of them counted only, and 1 unreadable line", d)
	}
}

// A rule an agent proposed names, in the session that was given it, the
// session, agent and model that wrote it.
func TestKnowledgeDeliveryNamesTheModelThatWroteARule(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	writer := &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.dana.ID, Task: "write", Harness: "claude", Model: "claude-opus-4-5",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/writer"}
	if err := f.db.CreateRun(ctx, writer); err != nil {
		t.Fatal(err)
	}
	raw, err := f.agent(writer, protocol.MethodKnowledgePropose, protocol.KnowledgeWriteParams{Type: "rule", Text: "Pin every action to a commit."})
	if err != nil {
		t.Fatal(err)
	}
	var proposed protocol.KnowledgeItemResult
	if err = json.Unmarshal(raw, &proposed); err != nil {
		t.Fatal(err)
	}
	given := f.run(f.dana, "claude", "given")
	gen, err := f.db.MarkKnowledgeResolve(ctx, given.ID, string(store.KnowledgeLaunch))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: given.ID, Member: given.MemberID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: store.KnowledgeLaunch,
		Channel: "system prompt", Attempt: "launch", Body: "the pack", InlineBody: "the pack", Lines: []store.KnowledgePackLine{
			{Form: store.KnowledgeFormInline, ItemID: proposed.Item.ID, Version: 1, Block: "reference", Shown: "title", Why: "proposed by this session"},
		}}); err != nil {
		t.Fatal(err)
	}
	out, err := f.svc.KnowledgeDelivery(ctx, f.dana.ID, protocol.KnowledgeDeliveryParams{RunID: string(given.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if d := out.Delivery; d == nil || len(d.Lines) != 1 || d.Lines[0].AuthorSession != string(writer.ID) || d.Lines[0].Harness != "claude" ||
		d.Lines[0].Model != "claude-opus-4-5" {
		t.Fatalf("delivery = %+v; want the rule's line naming session %s, claude and claude-opus-4-5", d, writer.ID)
	}
}

// The section shows the lines and text the route gave the agent, not the
// whole pack recorded beside them; an open that reached no agent shows
// the whole pack.
// A purge that deletes a pack's text leaves whether its open reached the
// agent: a given open still reads given, and one that reached no agent
// still reads not sent, each with the deleted-text notice.
func TestKnowledgeDeliveryOfAPurgedPackKeepsItsOutcome(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, inline, want string
	}{
		{name: "given open", inline: "the route's pack", want: protocol.KnowledgeGiven},
		{name: "open reaching no agent", want: protocol.KnowledgeNotReached},
	} {
		slug := strings.ReplaceAll(c.name, " ", "-")
		named := &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.dana.ID, Task: "named", Harness: "codex",
			Mode: domain.LaunchTUI, Status: domain.RunMerged, Branch: "cloudfield/named-" + slug}
		r := &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.dana.ID, Task: "ship", Harness: "codex",
			Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/" + slug}
		for _, run := range []*domain.Run{named, r} {
			if err := f.db.CreateRun(ctx, run); err != nil {
				t.Fatal(err)
			}
		}
		gen, err := f.db.MarkKnowledgeResolve(ctx, r.ID, string(store.KnowledgeOpen))
		if err != nil {
			t.Fatal(err)
		}
		lines := []store.KnowledgePackLine{{Form: store.KnowledgeFormFile, RunID: named.ID, Block: "reference", Shown: "title", Why: "recent"}}
		if c.inline != "" {
			lines = append(lines, store.KnowledgePackLine{Form: store.KnowledgeFormInline, RunID: named.ID, Block: "reference", Shown: "title", Why: "recent"})
		}
		d, err := f.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: r.ID, Member: r.MemberID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: store.KnowledgeOpen,
			Channel: "system prompt", Attempt: "a", Body: "the whole pack", InlineBody: c.inline, Unreached: c.inline == "", Lines: lines})
		if err != nil {
			t.Fatal(err)
		}
		if err = f.db.RecordKnowledgeWrite(ctx, d.ID, nil); err != nil {
			t.Fatal(err)
		}
		if err = f.db.DeleteRun(ctx, named.ID); err != nil {
			t.Fatal(err)
		}
		out, err := f.svc.KnowledgeDelivery(ctx, f.dana.ID, protocol.KnowledgeDeliveryParams{RunID: string(r.ID), Text: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := out.Delivery; got == nil || !got.Purged || got.Text != "" || got.State != c.want {
			t.Errorf("%s: delivery = %+v; want it purged, reading %s", c.name, got, c.want)
		}
	}
}

func TestKnowledgeDeliveryShowsWhatTheRouteGave(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, inline, wantText, wantWhy string
	}{
		{name: "on its route", inline: "the route's pack", wantText: "the route's pack", wantWhy: "inline"},
		{name: "reaching no agent", wantText: "the whole pack", wantWhy: "file"},
	} {
		r := &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.dana.ID, Task: "ship", Harness: "codex",
			Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/" + strings.ReplaceAll(c.name, " ", "-")}
		if err := f.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		gen, err := f.db.MarkKnowledgeResolve(ctx, r.ID, string(store.KnowledgeOpen))
		if err != nil {
			t.Fatal(err)
		}
		lines := []store.KnowledgePackLine{{Form: store.KnowledgeFormFile, RunID: r.ID, Block: "reference", Shown: "title", Why: "file"}}
		if c.inline != "" {
			lines = append(lines, store.KnowledgePackLine{Form: store.KnowledgeFormInline, RunID: r.ID, Block: "reference", Shown: "title", Why: "inline"})
		}
		d, err := f.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: r.ID, Member: r.MemberID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: store.KnowledgeOpen,
			Channel: "system prompt", Attempt: "a", Body: "the whole pack", InlineBody: c.inline, Unreached: c.inline == "", Lines: lines})
		if err != nil {
			t.Fatal(err)
		}
		if err = f.db.RecordKnowledgeWrite(ctx, d.ID, nil); err != nil {
			t.Fatal(err)
		}
		out, err := f.svc.KnowledgeDelivery(ctx, f.dana.ID, protocol.KnowledgeDeliveryParams{RunID: string(r.ID), Text: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := out.Delivery; got == nil || got.Text != c.wantText || len(got.Lines) != 1 || got.Lines[0].Why != c.wantWhy {
			t.Errorf("%s: delivery = %+v; want text %q and the one %s line", c.name, got, c.wantText, c.wantWhy)
		}
	}
}

// A pack recorded before v147 names no member, so after a handoff only
// workspace admins read its text, its old owner too, and the reason says
// so rather than naming a member the pack was made for.
func TestKnowledgeDeliveryOfALegacyPackAfterAHandoff(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	eli := f.member("Eli", domain.RoleCollaborator)
	r := &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.dana.ID, Task: "ship", Harness: "codex",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/legacy"}
	if err := f.db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	d := f.recordPack(r, "system prompt")
	raw, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err = raw.ExecContext(ctx, "UPDATE knowledge_deliveries SET member_id = '' WHERE id = ?", d.ID); err != nil {
		t.Fatal(err)
	}
	if err = f.db.TransferRunWithHandoff(ctx, &store.HandoffOutbox{ID: "ho-legacy", WorkspaceID: f.ws.ID, RunID: r.ID, ActorID: f.dana.ID,
		FromMemberID: f.dana.ID, ToMemberID: eli.ID}); err != nil {
		t.Fatal(err)
	}
	out, err := f.svc.KnowledgeDelivery(ctx, f.dana.ID, protocol.KnowledgeDeliveryParams{RunID: string(r.ID), Text: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := out.Delivery; got == nil || got.Text != "" || got.TextWithheld != protocol.KnowledgeTextHandedOff {
		t.Errorf("old owner's legacy delivery after the handoff = %+v; want the text withheld as handed off", got)
	}
}

// ownFixture is a workspace with its knowledge switch on, Dana granted
// and Ada its admin, and a service that applies each reader's reach.
func ownFixture(t *testing.T) (*fixture, *Service, *domain.Member) {
	t.Helper()
	f := newFixture(t)
	ctx := context.Background()
	if err := f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{Store: f.db, Bus: f.bus, Log: f.log})
	if err != nil {
		t.Fatal(err)
	}
	ada := f.member("Ada", domain.RoleAdmin)
	if _, err = f.db.SetWorkspaceOwner(ctx, f.ws.ID, ada.ID, f.member("Sam", domain.RoleSuperAdmin).ID); err != nil {
		t.Fatal(err)
	}
	f.grant(f.ws.ID, f.dana)
	return f, svc, ada
}

func (f *fixture) grant(ws domain.WorkspaceID, members ...*domain.Member) {
	f.t.Helper()
	for _, m := range members {
		if err := f.db.GrantWorkspace(context.Background(), ws, m.ID, ""); err != nil {
			f.t.Fatal(err)
		}
	}
}

// givePack records the pack svc resolves for r's owner as r's launch
// pack, its lines as the scheduler records them, and returns the text
// the route gave.
func (f *fixture) givePack(svc *Service, r *domain.Run) string {
	f.t.Helper()
	ctx := context.Background()
	whole, given, err := svc.KnowledgePack(ctx, r.MemberID, protocol.KnowledgeContextParams{RunID: string(r.ID)}, false, func(string) int { return 1 })
	if err != nil {
		f.t.Fatal(err)
	}
	var lines []store.KnowledgePackLine
	for _, form := range []struct {
		name  string
		lines []protocol.KnowledgeContextLine
	}{{store.KnowledgeFormFile, whole.Lines}, {store.KnowledgeFormInline, given.Lines}} {
		for _, l := range form.lines {
			line := store.KnowledgePackLine{ItemID: l.ID, Version: l.Version, Form: form.name, Block: l.Block, Shown: l.Shown, Why: l.Why}
			if l.Session {
				line.ItemID, line.RunID = "", domain.RunID(l.ID)
			}
			lines = append(lines, line)
		}
	}
	gen, err := f.db.MarkKnowledgeResolve(ctx, r.ID, string(store.KnowledgeLaunch))
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err = f.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: r.ID, Member: r.MemberID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: store.KnowledgeLaunch,
		Channel: "system prompt", Attempt: "launch", Body: whole.Text, InlineBody: given.Text, Lines: lines}); err != nil {
		f.t.Fatal(err)
	}
	return given.Text
}

// delivered is session r's Context section as reader reads it, with the
// whole response as JSON, and the ids of its lines.
func (f *fixture) delivered(svc *Service, reader *domain.Member, r *domain.Run, text bool) (*protocol.KnowledgeDelivery, string, map[string]bool) {
	f.t.Helper()
	out, err := svc.KnowledgeDelivery(context.Background(), reader.ID, protocol.KnowledgeDeliveryParams{RunID: string(r.ID), Text: text})
	if err != nil {
		f.t.Fatal(err)
	}
	if out.Delivery == nil {
		f.t.Fatalf("%s, text %v: no delivery", reader.DisplayName, text)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		f.t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, l := range out.Delivery.Lines {
		ids[l.ID] = true
	}
	return out.Delivery, string(raw), ids
}

// A member's own pin, decision and rule show in a session's Context
// section only to that member: a viewer of the session and a workspace
// admin get no line, count or text that names one, and still get the
// workspace's pin.
func TestKnowledgeDeliveryShowsAMembersOwnItemsOnlyToThatMember(t *testing.T) {
	f, svc, ada := ownFixture(t)
	ola := f.member("Ola", domain.RoleViewer)
	f.grant(f.ws.ID, ola)
	shared := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "The build cache needs its lock.", Pin: true}).Item
	own := map[string]string{}
	for _, item := range []protocol.MemoryItem{
		f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindConvention, Text: "Dana answers in short lines.", Pin: true, Scope: protocol.MemoryScopeMember}).Item,
		f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindDecision, Text: "Dana ships on Tuesdays.", Scope: protocol.MemoryScopeMember}).Item,
	} {
		own[item.ID] = item.Title
	}
	rule := f.rule(ada, protocol.KnowledgeWriteParams{Scope: "member", ScopeRef: string(f.dana.ID), Text: "Dana's sessions run the linter first."})
	own[rule.ID] = "Dana's sessions run the linter first."
	r := f.run(f.dana, "claude", "ship")
	given := f.givePack(svc, r)
	for id := range own {
		if !strings.Contains(given, id) {
			t.Fatalf("Dana's pack =\n%s\nwant her own item %s in it", given, id)
		}
	}
	for _, reader := range []*domain.Member{ola, ada, f.dana} {
		for _, text := range []bool{false, true} {
			d, raw, ids := f.delivered(svc, reader, r, text)
			if !ids[shared.ID] {
				t.Errorf("%s, text %v: lines %+v; want the workspace pin %s", reader.DisplayName, text, d.Lines, shared.ID)
			}
			if reader == f.dana {
				for id := range own {
					if !ids[id] {
						t.Errorf("Dana, text %v: lines %+v; want her own item %s", text, d.Lines, id)
					}
				}
				if text && d.Text != given {
					t.Errorf("Dana: text %q, withheld %q; want her pack's text", d.Text, d.TextWithheld)
				}
				continue
			}
			for id, title := range own {
				if strings.Contains(raw, id) || strings.Contains(raw, title) {
					t.Errorf("%s, text %v: delivery %s names Dana's own item %s %q", reader.DisplayName, text, raw, id, title)
				}
			}
			if d.Unreadable != 0 || d.Overflow != 0 || d.CountedOnly != 0 || d.Text != "" || d.TextWithheld != protocol.KnowledgeTextNotOwner {
				t.Errorf("%s, text %v: delivery %+v; want no count and the text withheld as not_owner", reader.DisplayName, text, d)
			}
		}
	}
	eve := f.member("Eve", domain.RoleCollaborator)
	f.grant(f.ws.ID, eve)
	workspaceOnly := f.run(eve, "claude", "review")
	given = f.givePack(svc, workspaceOnly)
	if d, _, ids := f.delivered(svc, ada, workspaceOnly, true); !ids[shared.ID] || d.Text != given {
		t.Errorf("Ada's delivery of a pack with workspace items only = %+v; want the workspace pin and the pack's text", d)
	}
}

// A member's own pin whose note came from a session in a workspace a
// reader does not reach is still left out without a count.
func TestKnowledgeDeliveryCountsNoOwnItemOutsideTheReadersReach(t *testing.T) {
	f, svc, _ := ownFixture(t)
	ctx := context.Background()
	lib := &domain.Workspace{Name: "lib", BaseBranch: domain.DefaultBaseBranch}
	if err := f.db.CreateWorkspace(ctx, lib); err != nil {
		t.Fatal(err)
	}
	vic := f.member("Vic", domain.RoleCollaborator)
	f.grant(f.ws.ID, vic)
	f.grant(lib.ID, f.dana)
	both := f.run(f.dana, "claude", "two repositories")
	if err := f.db.SetRunRepos(ctx, both.ID, []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main", BaseCommit: "abc"}}); err != nil {
		t.Fatal(err)
	}
	note, err := f.agentAdd(both, protocol.MemoryAddParams{Kind: protocol.MemoryKindConvention, Text: "Dana keeps lib and api in step."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Pin(ctx, f.dana.ID, protocol.MemoryPinParams{WorkspaceID: string(f.ws.ID), ID: note.Item.ID, Scope: protocol.MemoryScopeMember}); err != nil {
		t.Fatal(err)
	}
	r := f.run(f.dana, "claude", "ship")
	if given := f.givePack(svc, r); !strings.Contains(given, note.Item.ID) {
		t.Fatalf("Dana's pack =\n%s\nwant her pin %s in it", given, note.Item.ID)
	}
	if d, _, ids := f.delivered(svc, vic, r, false); ids[note.Item.ID] || d.Unreadable != 0 {
		t.Errorf("Vic's delivery = %+v; want no line and no count for Dana's pin", d)
	}
}

// An admin's own pin of another member's note stays the admin's line in
// the admin's session after the admin unpins it, and never becomes a
// line for the note's author.
func TestKnowledgeDeliveryKeepsAnUnpinnedOwnItemWithThePacksMember(t *testing.T) {
	f, svc, ada := ownFixture(t)
	ctx := context.Background()
	eve := f.member("Eve", domain.RoleCollaborator)
	f.grant(f.ws.ID, eve)
	note := f.memberAdd(eve, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "The staging deploy needs a fresh token."}).Item
	if _, err := svc.Pin(ctx, ada.ID, protocol.MemoryPinParams{WorkspaceID: string(f.ws.ID), ID: note.ID, Scope: protocol.MemoryScopeMember}); err != nil {
		t.Fatal(err)
	}
	r := f.run(ada, "claude", "deploy")
	if given := f.givePack(svc, r); !strings.Contains(given, note.ID) {
		t.Fatalf("Ada's pack =\n%s\nwant her pin %s in it", given, note.ID)
	}
	if _, err := svc.Unpin(ctx, ada.ID, protocol.MemoryUnpinParams{WorkspaceID: string(f.ws.ID), ID: note.ID}); err != nil {
		t.Fatal(err)
	}
	if d, _, ids := f.delivered(svc, ada, r, false); !ids[note.ID] {
		t.Errorf("Ada's delivery = %+v; want her unpinned pin %s", d, note.ID)
	}
	if d, raw, ids := f.delivered(svc, eve, r, true); ids[note.ID] || d.Unreadable != 0 || strings.Contains(raw, note.ID) {
		t.Errorf("Eve's delivery = %s; want no line, count or text naming %s", raw, note.ID)
	}
}

// A member's own pin removed after the pack leaves no line or count for
// anyone else; the pack's member still sees it counted.
func TestKnowledgeDeliveryCountsARemovedOwnItemOnlyForThePacksMember(t *testing.T) {
	f, svc, ada := ownFixture(t)
	ctx := context.Background()
	ola := f.member("Ola", domain.RoleViewer)
	f.grant(f.ws.ID, ola)
	pin := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindConvention, Text: "Dana reviews her own migrations.", Pin: true, Scope: protocol.MemoryScopeMember}).Item
	r := f.run(f.dana, "claude", "ship")
	if given := f.givePack(svc, r); !strings.Contains(given, pin.ID) {
		t.Fatalf("Dana's pack =\n%s\nwant her pin %s in it", given, pin.ID)
	}
	if _, err := svc.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: string(f.ws.ID), ID: pin.ID}); err != nil {
		t.Fatal(err)
	}
	if d, _, ids := f.delivered(svc, ola, r, false); ids[pin.ID] || d.Unreadable != 0 {
		t.Errorf("Ola's delivery = %+v; want no line and no count for Dana's removed pin", d)
	}
	if d, raw, ids := f.delivered(svc, ada, r, true); ids[pin.ID] || strings.Contains(raw, pin.Title) || d.Unreadable != 0 || !d.Purged || d.Text != "" {
		t.Errorf("admin's delivery = %s; want the pack purged, no text, and no line or count for Dana's removed pin", raw)
	}
	if d, _, _ := f.delivered(svc, f.dana, r, false); d.Unreadable != 1 {
		t.Errorf("Dana's delivery = %+v; want her removed pin counted", d)
	}
}

// After a handoff the new owner gets no line, count or text of the
// previous owner's own items in the pack made for them.
func TestKnowledgeDeliveryShowsANewOwnerNoneOfThePreviousOwnersItems(t *testing.T) {
	f, svc, _ := ownFixture(t)
	ctx := context.Background()
	eli := f.member("Eli", domain.RoleCollaborator)
	f.grant(f.ws.ID, eli)
	shared := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "The build cache needs its lock.", Pin: true}).Item
	kept := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindConvention, Text: "Dana answers in short lines.", Pin: true, Scope: protocol.MemoryScopeMember}).Item
	removed := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindConvention, Text: "Dana reviews her own migrations.", Pin: true, Scope: protocol.MemoryScopeMember}).Item
	r := f.run(f.dana, "claude", "ship")
	f.givePack(svc, r)
	if err := f.db.TransferRunWithHandoff(ctx, &store.HandoffOutbox{ID: "ho-own", WorkspaceID: f.ws.ID, RunID: r.ID, ActorID: f.dana.ID,
		FromMemberID: f.dana.ID, ToMemberID: eli.ID}); err != nil {
		t.Fatal(err)
	}
	d, raw, ids := f.delivered(svc, eli, r, true)
	if !ids[shared.ID] || ids[kept.ID] || ids[removed.ID] || strings.Contains(raw, kept.Title) || strings.Contains(raw, removed.Title) ||
		d.Unreadable != 0 || d.Text != "" || d.TextWithheld != protocol.KnowledgeTextMadeForAnother {
		t.Errorf("Eli's delivery = %s; want the workspace pin only, no count, and the text withheld as made for another", raw)
	}
	// Removing a note deletes the text of every pack holding it.
	if _, err := svc.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: string(f.ws.ID), ID: removed.ID}); err != nil {
		t.Fatal(err)
	}
	if d, raw, ids = f.delivered(svc, eli, r, true); !ids[shared.ID] || ids[kept.ID] || ids[removed.ID] || d.Unreadable != 0 || d.Text != "" {
		t.Errorf("Eli's delivery after Dana removed a pin = %s; want the workspace pin only, no count and no text", raw)
	}
}
