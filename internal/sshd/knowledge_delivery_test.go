package sshd

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/memory"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// newScopedMemoryEnv is newMemoryEnv with workspace access enforced, in
// sshd and in team memory alike.
func newScopedMemoryEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	log, err := events.OpenSQLiteLog(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("event log: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	bus, err := events.NewInProc(ctx, log)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	return newScopedTestEnv(t, func(c *Config) {
		c.Bus = bus
		svc, merr := memory.New(memory.Config{Store: testDB(c.Store), Bus: bus, Log: log})
		if merr != nil {
			t.Fatalf("memory: %v", merr)
		}
		c.Services.Memory = svc
	})
}

// A member who may view a session reads its newest pack for the Context
// section: nothing while the knowledge switch is off, only the lines they
// may read, and the pack's text only as the member it was given to or an
// admin. A handoff keeps the text the giver's, and a purge leaves the
// lines it did not erase.
func TestKnowledgeDeliveryOverSSH(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newScopedMemoryEnv(t)
	ws := e.ws.ID
	join := func(name string, role domain.Role, granted bool) (*protocol.Client, *domain.Member) {
		key, m := addMember(t, e, name, role, false)
		if granted {
			if err := e.db.GrantWorkspace(ctx, ws, m.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
		}
		return controlAs(t, e, key), m
	}
	caraC, cara := join("Cara", domain.RoleCollaborator, true)
	bobC, bob := join("Bob", domain.RoleCollaborator, true)
	vicC, _ := join("Vic", domain.RoleViewer, true)
	olaC, _ := join("Ola", domain.RoleCollaborator, false)
	adminC := controlClient(t, e)

	session := func(owner *domain.Member, task string) *domain.Run {
		r := &domain.Run{WorkspaceID: ws, MemberID: owner.ID, Task: task, Harness: "claude", Mode: domain.LaunchTUI,
			Status: domain.RunRunning, Branch: "cloudfield/" + strings.Fields(task)[0]}
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	run, recent, unsent := session(cara, "ship the release"), session(bob, "fix the login page\nwith tests"), session(cara, "none yet")
	rule := func(text string) protocol.KnowledgeItem {
		var out protocol.KnowledgeItemResult
		if err := adminC.Call(protocol.MethodKnowledgeWrite, protocol.KnowledgeWriteParams{WorkspaceID: string(ws), Type: "rule", Text: text}, &out); err != nil {
			t.Fatalf("knowledge.write: %v", err)
		}
		return out.Item
	}
	full, indexed := rule("Run make lint before every push."), rule("Keep pull requests under 400 lines.")
	var note protocol.MemoryAddResult
	if err := adminC.Call(protocol.MethodMemoryAdd, protocol.MemoryAddParams{WorkspaceID: string(ws), Kind: protocol.MemoryKindConvention,
		Text: "Use bun in web/.", Pin: true}, &note); err != nil {
		t.Fatalf("memory.add --pin: %v", err)
	}
	gen, err := e.db.MarkKnowledgeResolve(ctx, run.ID, string(store.KnowledgeLaunch))
	if err != nil {
		t.Fatal(err)
	}
	const body = "<cloudfield-context>the pack</cloudfield-context>"
	delivered, err := e.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: run.ID, Member: run.MemberID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: store.KnowledgeLaunch,
		Channel: "system prompt", Attempt: "launch", Body: body, InlineBody: body, Lines: []store.KnowledgePackLine{
			{Form: store.KnowledgeFormInline, ItemID: full.ID, Version: 1, Block: "authority", Shown: "full", Why: "always on for this workspace"},
			{Form: store.KnowledgeFormInline, ItemID: indexed.ID, Version: 1, Block: "authority", Shown: "indexed", Why: "always on for this workspace"},
			{Form: store.KnowledgeFormInline, ItemID: note.Item.ID, Version: 1, Block: "reference", Shown: "title", Why: "pinned note"},
			{Form: store.KnowledgeFormInline, RunID: recent.ID, Block: "reference", Shown: "omitted", Why: "finished in the last 48h"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	read := func(c *protocol.Client, r *domain.Run, text bool) protocol.KnowledgeDeliveryResult {
		t.Helper()
		var out protocol.KnowledgeDeliveryResult
		if cerr := c.Call(protocol.MethodKnowledgeDelivery, protocol.KnowledgeDeliveryParams{RunID: string(r.ID), Text: text}, &out); cerr != nil {
			t.Fatalf("knowledge.delivery %s: %v", r.ID, cerr)
		}
		return out
	}

	if got := read(caraC, run, true); got.SwitchedOn || got.Delivery != nil {
		t.Fatalf("delivery with the switch off = %+v; want nothing but the switch", got)
	}
	if err = e.db.SetWorkspaceKnowledge(ctx, ws, true); err != nil {
		t.Fatal(err)
	}
	if got := read(caraC, unsent, true); !got.SwitchedOn || got.Delivery != nil {
		t.Fatalf("delivery of a session given no pack = %+v; want the switch and no delivery", got)
	}

	own := read(caraC, run, false).Delivery
	if own == nil || own.Seq != 1 || own.Event != "launch" || own.Channel != "system prompt" || own.FileState != "pending" || own.State != protocol.KnowledgeNotWritten || own.FileError != "" ||
		own.Text != "" || own.TextWithheld != "" || own.Overflow != 1 || own.Unreadable != 0 || len(own.Lines) != 4 {
		t.Fatalf("owner's delivery = %+v; want v1, its text readable but not sent unasked, one item over budget and four lines", own)
	}
	if got := read(caraC, run, true).Delivery; got == nil || got.Text != body {
		t.Errorf("owner's delivery with its text = %+v; want the pack's text", got)
	}
	admin, err := e.db.GetMember(ctx, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantLines := []protocol.KnowledgeDeliveryLine{
		{ID: full.ID, Version: 1, Block: "authority", Shown: "full", Why: "always on for this workspace", Kind: "rule",
			Title: full.Title, ApprovedBy: admin.DisplayName, Author: admin.DisplayName},
		{ID: indexed.ID, Version: 1, Block: "authority", Shown: "indexed", Why: "always on for this workspace", HeldBack: "id only",
			Kind: "rule", Title: indexed.Title, ApprovedBy: admin.DisplayName, Author: admin.DisplayName},
		{ID: note.Item.ID, Version: 1, Block: "reference", Shown: "title", Why: "pinned note", Kind: "knowledge", Title: "Use bun in web/.",
			Author: admin.DisplayName},
		{ID: string(recent.ID), Session: true, Block: "reference", Shown: "omitted", Why: "finished in the last 48h",
			HeldBack: "did not fit the reference block", Title: "fix the login page"},
	}
	for i, want := range wantLines {
		if got := own.Lines[i]; got != want {
			t.Errorf("line %d = %+v; want %+v", i, got, want)
		}
	}

	if got := read(vicC, run, true).Delivery; got == nil || got.Text != "" || got.TextWithheld != protocol.KnowledgeTextNotOwner || len(got.Lines) != 4 {
		t.Errorf("viewer's delivery = %+v; want every line and the text withheld as not theirs", got)
	}
	var perr *protocol.Error
	if err = olaC.Call(protocol.MethodKnowledgeDelivery, protocol.KnowledgeDeliveryParams{RunID: string(run.ID)}, nil); !errors.As(err, &perr) ||
		perr.Code != protocol.CodeNotFound {
		t.Errorf("delivery read by a member outside the workspace = %v; want not found", err)
	}
	if err = caraC.Call(protocol.MethodKnowledgeDelivery, protocol.KnowledgeDeliveryParams{}, nil); !errors.As(err, &perr) || perr.Message != "run_id is required" {
		t.Errorf("delivery without a session = %v; want run_id is required", err)
	}

	const writeErr = "write the session's instructions: no space left on device"
	if err = e.db.RecordKnowledgeWrite(ctx, delivered.ID, errors.New(writeErr)); err != nil {
		t.Fatal(err)
	}
	if got := read(caraC, run, false).Delivery; got == nil || got.FileState != "failed" || got.State != protocol.KnowledgeWriteFailed || got.FileError != writeErr {
		t.Errorf("delivery whose write failed = %+v; want file_state failed and the recorded error", got)
	}

	if err = e.db.TransferRunWithHandoff(ctx, &store.HandoffOutbox{ID: "ho-delivery", WorkspaceID: ws, RunID: run.ID, ActorID: cara.ID,
		FromMemberID: cara.ID, ToMemberID: bob.ID}); err != nil {
		t.Fatal(err)
	}
	if got := read(bobC, run, true).Delivery; got == nil || got.Text != "" || got.TextWithheld != protocol.KnowledgeTextMadeForAnother || len(got.Lines) != 4 {
		t.Errorf("new owner's delivery after the handoff = %+v; want its lines and the text withheld as made for another member", got)
	}
	if got := read(caraC, run, true).Delivery; got == nil || got.Text != body || got.TextWithheld != "" {
		t.Errorf("delivery after the handoff read by the member it was resolved for = %+v; want the pack's text", got)
	}
	if got := read(adminC, run, true).Delivery; got == nil || got.Text != body || got.TextWithheld != "" {
		t.Errorf("admin's delivery after the handoff = %+v; want the pack's text", got)
	}

	if err = adminC.Call(protocol.MethodMemoryRm, protocol.MemoryRmParams{WorkspaceID: string(ws), ID: note.Item.ID}, nil); err != nil {
		t.Fatalf("memory.rm: %v", err)
	}
	purged := read(caraC, run, true).Delivery
	if purged == nil || !purged.Purged || purged.Text != "" || purged.TextWithheld != "" || purged.Unreadable != 1 || len(purged.Lines) != 3 ||
		purged.Lines[2].ID != string(recent.ID) {
		t.Fatalf("delivery after its pinned note was removed, read by the member it was made for = %+v; want its text purged and the note's line unreadable", purged)
	}
	if got := read(adminC, run, true).Delivery; got == nil || !got.Purged || got.Text != "" || got.Unreadable != 0 || len(got.Lines) != 3 {
		t.Errorf("admin's delivery after its pinned note was removed = %+v; want its text purged and no line or count for the note", got)
	}
	if got := fmt.Sprint(purged.Lines[0].ID, purged.Lines[1].ID); got != fmt.Sprint(full.ID, indexed.ID) {
		t.Errorf("rule lines after the purge = %s; want both rules", got)
	}
}

// An owner, or an admin, who cannot read a line the pack names is told
// the text is withheld for that reason, not that it is someone else's.
func TestKnowledgeDeliveryWithholdsTextNamingAnUnreadableLine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newScopedMemoryEnv(t)
	other := &domain.Workspace{Name: "billing", BaseBranch: domain.DefaultBaseBranch}
	if err := e.db.CreateWorkspace(ctx, other); err != nil {
		t.Fatal(err)
	}
	key, cara := addMember(t, e, "Cara", domain.RoleCollaborator, false)
	for _, ws := range []domain.WorkspaceID{e.ws.ID, other.ID} {
		if err := e.db.GrantWorkspace(ctx, ws, cara.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
	}
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: cara.ID, Task: "ship", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/ship"}
	elsewhere := &domain.Run{WorkspaceID: other.ID, MemberID: cara.ID, Task: "bill", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/bill"}
	for _, r := range []*domain.Run{run, elsewhere} {
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	gen, err := e.db.MarkKnowledgeResolve(ctx, run.ID, string(store.KnowledgeLaunch))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: run.ID, Member: run.MemberID, Resolve: gen, Seq: 1, Hash: "sha256:1", Event: store.KnowledgeLaunch,
		Channel: "system prompt", Attempt: "launch", Body: "the pack", InlineBody: "the pack", Lines: []store.KnowledgePackLine{
			{Form: store.KnowledgeFormInline, RunID: elsewhere.ID, Block: "reference", Shown: "title", Why: "finished in the last 48h"},
		}}); err != nil {
		t.Fatal(err)
	}
	if err = e.db.SetWorkspaceKnowledge(ctx, e.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	if err = e.db.RevokeWorkspaceGrant(ctx, other.ID, cara.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	var out protocol.KnowledgeDeliveryResult
	if err = controlAs(t, e, key).Call(protocol.MethodKnowledgeDelivery, protocol.KnowledgeDeliveryParams{RunID: string(run.ID), Text: true}, &out); err != nil {
		t.Fatal(err)
	}
	if d := out.Delivery; d == nil || d.Text != "" || d.TextWithheld != protocol.KnowledgeTextUnreadable || d.Unreadable != 1 || len(d.Lines) != 0 {
		t.Fatalf("owner's delivery naming a session she no longer reaches = %+v; want the text withheld as unreadable", d)
	}
}
