package assistant

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// TestStatePackReadsCarriedQuestionByReader: a carried session's question
// in the wake batch of a member it was handed to, who does not own the tree
// it wrote for, reads as the line in its text and its options' labels, with no
// asker's reason; its option ids, pick and default stay. The tree's owner
// reads the question as written. A wake turn's prompt reads the same.
func TestStatePackReadsCarriedQuestionByReader(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	ws := &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	members := map[string]domain.MemberID{}
	for _, name := range []string{"ada", "di"} {
		m := &domain.Member{DisplayName: name, TailnetLogin: name + "@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		members[name] = m.ID
		if err = db.GrantWorkspace(ctx, ws.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	// Ada carries both sessions; she hands "handed" to Di, who adopts it.
	runs := map[string]*domain.Run{}
	for _, name := range []string{"kept", "handed"} {
		r := &domain.Run{WorkspaceID: ws.ID, MemberID: members["ada"], Task: "ship it", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
		if err = db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		runs[name] = r
	}
	if _, err = db.AdoptCarriedTrees(ctx, members["ada"], []domain.RunID{runs["kept"].ID, runs["handed"].ID}, "dev-test", now); err != nil {
		t.Fatalf("carry the trees: %v", err)
	}
	questions := map[string]*store.Question{}
	for _, name := range []string{"kept", "handed"} {
		options := []store.QuestionOption{{ID: "wait", Label: "quokkawait"}, {ID: "go", Label: "quokkago"}}
		q := &store.Question{RunID: runs[name].ID, Source: store.QuestionFromAsk, IdempotencyKey: "k-" + name, Text: "quokkaquestion: which way?",
			Options: options, Pick: "go", Reason: "quokkareason", Default: "wait", Urgency: protocol.QuestionUrgencyBlocking, CreatedAt: now}
		if _, err = db.CreateQuestion(ctx, q, 0); err != nil {
			t.Fatal(err)
		}
		questions[name] = q
	}
	if err = db.TransferRun(ctx, runs["handed"].ID, members["di"]); err != nil {
		t.Fatal(err)
	}
	if err = db.AdoptRun(ctx, runs["handed"].ID, members["di"]); err != nil {
		t.Fatal(err)
	}
	q := questions["handed"]
	for i, e := range []struct {
		member domain.MemberID
		q      *store.Question
	}{{members["ada"], questions["kept"]}, {members["di"], q}} {
		if _, err = db.RecordMemberEvent(ctx, &store.MemberEvent{MemberID: e.member, RunID: e.q.RunID, NeedKey: domain.QuestionNeed(e.q.ID),
			Kind: memberevent.KindQuestion, Priority: 1, State: store.MemberEventOpen, CreatedAt: now.Add(time.Duration(i+1) * time.Second),
			Payload: store.MemberEventPayload{WorkspaceID: ws.ID, Urgency: protocol.QuestionUrgencyBlocking, Route: "test"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.PlaceUnplacedEvents(ctx, now); err != nil {
		t.Fatal(err)
	}
	batch := map[domain.MemberID]string{}
	for _, member := range members {
		batches, berr := db.WakeBatches(ctx, member)
		if berr != nil || len(batches) != 1 {
			t.Fatalf("wake batches of %s = %v, %v; want one", member, batches, berr)
		}
		batch[member] = batches[0].ID
	}
	if _, err = db.CloseWakeBatches(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, id := range batch {
		if _, err = db.ClaimWake(ctx, id, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	carried := carry.NewService(db, &carrytest.Marks{}, nil)
	pack := func(member domain.MemberID) *StatePack {
		t.Helper()
		p, err := BuildStatePack(ctx, db, carried, member, batch[member], now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	read := map[string]string{}
	for _, u := range pack(members["di"]).Untrusted {
		read[strings.TrimPrefix(u.Label, "question "+q.ID+" ")] = u.Text
	}
	want := map[string]string{
		"text": carry.HiddenLineNoName, "option 1 id": "wait", "option 1 label": carry.HiddenLineNoName,
		"option 2 id": "go", "option 2 label": carry.HiddenLineNoName, "asker's pick": "go", "default": "wait",
	}
	for label, text := range want {
		if read[label] != text {
			t.Errorf("the new owner's Assistant reads the question's %s as %q, want %q", label, read[label], text)
		}
	}
	if reason, ok := read["asker's reason"]; ok {
		t.Errorf("the new owner's Assistant reads the asker's reason %q", reason)
	}
	if text := pack(members["di"]).Text(); strings.Contains(text, "quokka") {
		t.Errorf("the new owner's wake pack holds the carried session's text:\n%s", text)
	}
	if text := pack(members["ada"]).Text(); !strings.Contains(text, "quokkaquestion") || !strings.Contains(text, "quokkawait") ||
		!strings.Contains(text, "quokkareason") {
		t.Errorf("the owner's wake pack does not hold the question as written:\n%s", text)
	}
	prompt := func(member domain.MemberID) string {
		t.Helper()
		state, err := db.WakeState(ctx, member, batch[member])
		if err != nil {
			t.Fatal(err)
		}
		text, err := WakePack(carried)(ctx, member, state)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	if text := prompt(members["di"]); strings.Contains(text, "quokka") || !strings.Contains(text, carry.HiddenLineNoName) {
		t.Errorf("the new owner's wake turn prompt holds the carried session's text:\n%s", text)
	}
	if text := prompt(members["ada"]); !strings.Contains(text, "quokkaquestion") {
		t.Errorf("the owner's wake turn prompt does not hold the question as written:\n%s", text)
	}
}
