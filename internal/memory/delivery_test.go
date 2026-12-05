package memory

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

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
