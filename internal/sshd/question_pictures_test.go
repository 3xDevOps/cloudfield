package sshd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type revisionGit struct {
	GitTransport
	state   gitengine.CheckoutState
	unknown bool
}

func (g revisionGit) CheckoutState(domain.RunID) (gitengine.CheckoutState, bool) {
	return g.state, !g.unknown
}

// Needs you shows each picture as the server keeps it, whether its packet
// has expired, and the asking session's checkout HEAD now, which is empty
// while the checkout differs from HEAD or changed since the last snapshot.
func TestNeedsYouShowsPictureExpiryAndTheCurrentRevision(t *testing.T) {
	e, svc := newQuestionEnv(t)
	transport := e.srv.cfg.Git
	at := time.Now()
	clean := gitengine.CheckoutState{Head: "c2", Tree: "t2", Clean: true, At: at, Changed: at.Add(-time.Second)}
	id := askPictures(t, e, svc, e.run, "k1", false)
	listed := func(state gitengine.CheckoutState) *protocol.AttentionQuestion {
		t.Helper()
		e.srv.cfg.Git = revisionGit{GitTransport: transport, state: state}
		item := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{WorkspaceID: string(e.ws.ID)})[e.run.ID]
		if item.Question == nil || item.Question.ID != id {
			t.Fatalf("Needs you lists %+v, want question %s", item, id)
		}
		return item.Question
	}

	q := listed(clean)
	want := protocol.QuestionPicture{PacketID: retainPictures(t, e, e.run), ArtifactID: "ar2", Viewport: protocol.PictureViewportDesktop,
		Caption: "Merged", Alt: "The pull request merged", Digest: "sha256:ar2", Revision: "c1", Verified: true, Width: 1280, Height: 800}
	if q.CurrentRevision != "c2" || q.Options[1].Pictures[0] != want {
		t.Fatalf("listed current revision %q, picture %+v; want c2 and %+v", q.CurrentRevision, q.Options[1].Pictures[0], want)
	}
	dirty := clean
	dirty.Clean = false
	changed := clean
	changed.Changed = at.Add(time.Second)
	for name, state := range map[string]gitengine.CheckoutState{"dirty": dirty, "changed since the snapshot": changed} {
		if q = listed(state); q.CurrentRevision != "" {
			t.Fatalf("%s checkout: current revision %q, want none", name, q.CurrentRevision)
		}
	}

	if err := e.db.DeleteEvidencePacket(t.Context(), want.PacketID); err != nil {
		t.Fatal(err)
	}
	if q = listed(clean); !q.Options[1].Pictures[0].Expired {
		t.Fatalf("picture of a removed packet = %+v, want expired", q.Options[1].Pictures[0])
	}
}

// An option whose pictures expired, or were verified at a revision the
// session's checkout has left, cannot be picked; words can, an unverified
// picture never blocks, and while the checkout is unknown only expiry does.
func TestAnOptionWithOutOfDatePicturesIsRefused(t *testing.T) {
	e, svc := newQuestionEnv(t)
	owner := e.srv.Local(e.member.ID)
	transport := e.srv.cfg.Git
	at := time.Now()
	checkout := func(head string, clean, known bool) {
		e.srv.cfg.Git = revisionGit{GitTransport: transport, unknown: !known,
			state: gitengine.CheckoutState{Head: head, Tree: "t", Clean: clean, At: at}}
	}
	refused := func(id, want string) {
		t.Helper()
		_, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2})
		if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, want) ||
			questionRefusal(t, perr) != (protocol.QuestionRefusal{Reason: protocol.ErrorReasonPicturesOutOfDate, Version: 2, State: protocol.QuestionOpen}) {
			t.Fatalf("answer picking merge = %v %s, want pictures_out_of_date naming %q", perr, perr.Data, want)
		}
	}
	answered := func(id string, p protocol.QuestionAnswerParams) {
		t.Helper()
		p.QuestionID = id
		if _, perr := answerVersioned(t, owner, p); perr != nil {
			t.Fatalf("answer %+v = %v", p, perr)
		}
	}

	moved := askPictures(t, e, svc, e.run, "k1", false)
	checkout("c2", true, true)
	refused(moved, "picture 1 was taken at c1 and the session's checkout has changed since")
	checkout("c1", false, true)
	refused(moved, "picture 1 was taken at c1")
	answered(moved, protocol.QuestionAnswerParams{Text: "Merge it anyway", Version: 2})

	unknown := askPictures(t, e, svc, e.run, "k2", false)
	checkout("", false, false)
	answered(unknown, protocol.QuestionAnswerParams{OptionID: "merge", Version: 2})

	same := askPictures(t, e, svc, e.run, "k3", false)
	checkout("c1", true, true)
	answered(same, protocol.QuestionAnswerParams{OptionID: "merge", Version: 2})

	dirty := true
	unverified := handlerPacket("pk-dirty", e.ws.ID, e.run.ID, e.member.ID)
	unverified.Captures = []protocol.DevArtifact{{ID: "ar2", RunID: string(e.run.ID), ContentType: "image/png", Bytes: 3,
		Width: 1280, Height: 800, GitHead: "c0", Dirty: &dirty, Digest: "sha256:ar2"}}
	if err := e.db.CreateEvidencePacket(t.Context(), unverified); err != nil {
		t.Fatal(err)
	}
	shown := askOwner(t, svc, e.run.ID, "k4", pictureChoice(unverified.ID, "ar2", false))
	checkout("c2", true, true)
	answered(shown, protocol.QuestionAnswerParams{OptionID: "merge", Version: 1})

	gone := askPictures(t, e, svc, e.run, "k5", false)
	packet := retainPictures(t, e, e.run)
	if err := e.db.DeleteEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}
	checkout("", false, false)
	refused(gone, "picture 1's packet "+packet+" has expired")
	assistant := e.srv.AssistantLocal(e.member.ID)
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: gone, OptionID: "merge", Version: 2})
	if _, perr := assistant.Call(t.Context(), protocol.MethodQuestionAnswer, raw); perr == nil || questionRefusal(t, perr).Reason != protocol.ErrorReasonPicturesOutOfDate {
		t.Fatalf("Assistant's answer picking merge = %v, want pictures_out_of_date", perr)
	}
	answered(gone, protocol.QuestionAnswerParams{Text: "Ship it", Version: 2})
}
