package coord

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type packetBook map[string]*store.EvidencePacket

func (b packetBook) GetEvidencePacket(_ context.Context, id string) (*store.EvidencePacket, error) {
	p, ok := b[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	c := *p
	return &c, nil
}

func (b packetBook) GetRunEvidencePacket(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, id string) (*store.EvidencePacket, error) {
	p, err := b.GetEvidencePacket(ctx, id)
	if err == nil && (p.WorkspaceID != workspace || p.RunID != run) {
		return nil, store.ErrNotFound
	}
	return p, err
}

func withPackets(c *Config) { c.EvidencePackets = packetBook{} }

// retain records packet id as run's, in its workspace, holding a clean
// capture at commit c1 for each artifact.
func (h *coordHarness) retain(run domain.RunID, id string, artifacts ...string) *store.EvidencePacket {
	clean := false
	p := &store.EvidencePacket{ID: id, WorkspaceID: h.workspace, RunID: run, Availability: store.EvidenceAvailable}
	for _, a := range artifacts {
		p.Captures = append(p.Captures, store.DevelopmentArtifact{ID: a, RunID: string(run), Width: 1280, Height: 800,
			GitHead: "c1", Dirty: &clean, Digest: "sha256:" + a})
	}
	h.svc.cfg.EvidencePackets.(packetBook)[id] = p
	return p
}

// A picture names a capture the asking session retained in its own
// workspace, in a packet that has not expired; the server fills its
// digest, revision, verified flag and size from that record and ignores
// what the asker sent, and a read says when the packet expired since.
func TestAskPicturesAreTheSessionsOwnRetainedCaptures(t *testing.T) {
	h := newHarness(t, 2, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	run, other := h.run(0), h.run(1)
	h.retain(run, "pk1", "ar1", "ar2", "ar9")
	h.retain(other, "theirs", "ar2")
	h.retain(run, "elsewhere", "ar2").WorkspaceID = "another-workspace"
	past := h.svc.now().Add(-time.Minute)
	h.retain(run, "old", "ar2").ExpiresAt = &past
	h.retain(run, "swept", "ar2").Availability = store.EvidenceExpired
	h.retain(run, "undigested", "ar2").Captures[0].Digest = ""

	for _, c := range []struct{ packet, artifact, want string }{
		{"theirs", "ar2", "packet theirs is not one this session retained"},
		{"elsewhere", "ar2", "packet elsewhere is not one this session retained"},
		{"missing", "ar2", "packet missing is not one this session retained"},
		{"old", "ar2", "packet old has expired"},
		{"swept", "ar2", "packet swept has expired"},
		{"pk1", "ar7", "capture ar7 is not in packet pk1"},
		{"undigested", "ar2", "capture ar2 in packet undigested was retained before pictures carried a digest"},
	} {
		p := pictureAsk("bad-"+c.packet+c.artifact, "ar2")
		p.Options[1].Pictures[0].PacketID, p.Options[1].Pictures[0].ArtifactID = c.packet, c.artifact
		if _, perr := h.svc.Ask(ctx, run, p); perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, c.want) {
			t.Errorf("picture %s/%s: ask = %v, want invalid params naming %q", c.packet, c.artifact, perr, c.want)
		}
	}

	asked, perr := h.svc.Ask(ctx, run, pictureAsk("k1", "ar2"))
	if perr != nil {
		t.Fatal(perr)
	}
	next := pictureAsk("k2", "ar2")
	next.Replaces = asked.QuestionID
	next.Options[1].Pictures[0].PacketID = "theirs"
	if _, perr = h.svc.Ask(ctx, run, next); perr == nil || !strings.Contains(perr.Message, "packet theirs is not one this session retained") {
		t.Fatalf("replacement with another session's packet = %v", perr)
	}
	dirty := true
	h.svc.cfg.EvidencePackets.(packetBook)["pk1"].Captures[1].Dirty = &dirty
	next.Options[1].Pictures[0].PacketID = "pk1"
	if _, perr = h.svc.Ask(ctx, run, next); perr != nil {
		t.Fatal(perr)
	}
	record, perr := h.svc.QuestionRecord(ctx, run, protocol.CoordQuestionParams{QuestionID: asked.QuestionID, Version: 2})
	if perr != nil {
		t.Fatal(perr)
	}
	want := protocol.QuestionPicture{PacketID: "pk1", ArtifactID: "ar2", Viewport: protocol.PictureViewportPhone, Caption: "Merged",
		Alt: "The pull request merged", Digest: "sha256:ar2", Revision: "c1", Width: 1280, Height: 800}
	if got := record.Options[1].Pictures; len(got) != 1 || got[0] != want {
		t.Fatalf("stored picture = %+v, want %+v: from the dirty record, not the asker", got, want)
	}
	if got := record.Options[0].Pictures[0]; !got.Verified || got.Revision != "c1" {
		t.Fatalf("clean capture's picture = %+v, want verified at c1", got)
	}
	h.svc.cfg.EvidencePackets.(packetBook)["pk1"].ExpiresAt = &past
	if record, perr = h.svc.QuestionRecord(ctx, run, protocol.CoordQuestionParams{QuestionID: asked.QuestionID, Version: 2}); perr != nil ||
		!record.Options[0].Pictures[0].Expired || !record.Options[1].Pictures[0].Expired {
		t.Fatalf("pictures of an expired packet = %+v, %v; want expired", record.Options, perr)
	}
}

// coord.question shows a stored picture naming another session's packet
// as expired: only the asking session's packets count.
func TestQuestionReadCountsOnlyTheSessionsOwnPackets(t *testing.T) {
	h := newHarness(t, 2, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	h.retain(h.run(1), "pk2", "ar1")
	q := &store.Question{RunID: h.run(0), Source: store.QuestionFromAsk, IdempotencyKey: "stored", Text: "Merge #12?", Default: "wait",
		Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge", Pictures: []store.QuestionPicture{
			{PacketID: "pk2", ArtifactID: "ar1", Viewport: protocol.PictureViewportDesktop, Caption: "Merged", Alt: "Merged"}}}}}
	if _, err := h.db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	record, perr := h.svc.QuestionRecord(ctx, h.run(0), protocol.CoordQuestionParams{QuestionID: q.ID, Version: 1})
	if perr != nil || !record.Options[1].Pictures[0].Expired {
		t.Fatalf("picture of another session's packet = %+v, %v; want expired", record.Options, perr)
	}
}
