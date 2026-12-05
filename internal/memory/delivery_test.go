package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (f *fixture) recordPack(run *domain.Run, channel string, lines ...store.KnowledgePackLine) *store.KnowledgeDelivery {
	f.t.Helper()
	ctx := context.Background()
	gen, err := f.db.MarkKnowledgeResolve(ctx, run.ID, string(store.KnowledgeLaunch))
	if err != nil {
		f.t.Fatal(err)
	}
	d, err := f.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: run.ID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: store.KnowledgeLaunch,
		Channel: channel, Attempt: "launch", Body: "the pack", Lines: lines})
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

// A pack is given only once its route carried it at launch: never while
// its write is pending or failed. A pack on the first-message route only
// goes with that message, whatever the session's task, title or mode.
func TestKnowledgeDeliveryStatesWhetherThePackReachedTheAgent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, task, title, channel string
		acp                        bool
		write                      error
		written                    bool
		want                       string
	}{
		{name: "pending write", task: "ship", channel: "system prompt", want: protocol.KnowledgeNotWritten},
		{name: "written", task: "ship", channel: "system prompt", written: true, want: protocol.KnowledgeGiven},
		{name: "failed write", task: "ship", channel: "system prompt", written: true, write: errors.New("disk full"), want: protocol.KnowledgeWriteFailed},
		{name: "taskless Enhanced before its first message", channel: "first message", acp: true, written: true, want: protocol.KnowledgeFirstMessage},
		{name: "titled after a wake gave the brief to its first message", title: "fix the build", channel: "first message", acp: true, written: true, want: protocol.KnowledgeFirstMessage},
		{name: "switched to Standard before its first message", channel: "first message", written: true, want: protocol.KnowledgeFirstMessage},
		{name: "Enhanced with a task", task: "ship", channel: "first message", acp: true, written: true, want: protocol.KnowledgeFirstMessage},
	} {
		r := &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.dana.ID, Task: c.task, Title: c.title, Harness: "codex", ACP: c.acp,
			Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "aether/" + strings.ReplaceAll(c.name, " ", "-")}
		if err := f.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		d := f.recordPack(r, c.channel)
		if c.written {
			if err := f.db.RecordKnowledgeWrite(ctx, d.ID, c.write); err != nil {
				t.Fatal(err)
			}
		}
		out, err := f.svc.KnowledgeDelivery(ctx, f.dana.ID, protocol.KnowledgeDeliveryParams{RunID: string(r.ID)})
		if err != nil {
			t.Fatal(err)
		}
		if out.Delivery == nil || out.Delivery.State != c.want {
			t.Errorf("%s: delivery = %+v; want state %s", c.name, out.Delivery, c.want)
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
		store.KnowledgePackLine{ItemID: hidden, Version: 1, Block: "authority", Shown: "indexed", Why: "always on for this workspace"},
		store.KnowledgePackLine{ItemID: indexed, Version: 1, Block: "authority", Shown: "indexed", Why: "always on for this workspace"},
		store.KnowledgePackLine{ItemID: counted, Version: 1, Block: "authority", Shown: "omitted", Why: "always on for this workspace"},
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
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "aether/writer"}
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
	if _, err = f.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: given.ID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: store.KnowledgeLaunch,
		Channel: "system prompt", Attempt: "launch", Body: "the pack", Lines: []store.KnowledgePackLine{
			{ItemID: proposed.Item.ID, Version: 1, Block: "reference", Shown: "title", Why: "proposed by this session"},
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
