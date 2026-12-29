package slack

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestDailySlackUnlinkKeepsReplacementLink: an unlink of the link a card
// showed sends that link its last message and removes only that link; a
// link made since is kept.
func TestDailySlackUnlinkKeepsReplacementLink(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.link()
	shown := func(l protocol.SlackLink) bool { return l.UserID == "U1" }

	h.slack.posting = func(slackCall) {
		h.slack.posting = nil
		if err := h.db.PutSlackLink(bg, &store.SlackLink{Member: h.ada.ID, TeamID: "T1", UserID: "U2", Channel: "D2", CreatedAt: time.Now()}); err != nil {
			t.Error(err)
		}
	}
	if _, err := h.svc.UnlinkShown(bg, h.ada.ID, shown, "you unlinked it", "the test"); !errors.Is(err, sshd.ErrSlackLinkChanged) {
		t.Fatalf("unlink while the link was replaced = %v, want ErrSlackLinkChanged", err)
	}
	if posts := h.slack.posts(); len(posts) != 1 || posts[0].Channel != "D1" {
		t.Fatalf("last messages = %+v, want one to the link the card showed", posts)
	}
	if link, err := h.db.GetSlackLink(bg, h.ada.ID); err != nil || link.UserID != "U2" {
		t.Fatalf("link after the unlink = %+v, %v; want the replacement kept", link, err)
	}

	if _, err := h.svc.UnlinkShown(bg, h.ada.ID, shown, "you unlinked it", "the test"); !errors.Is(err, sshd.ErrSlackLinkChanged) {
		t.Fatalf("unlink of a link the card did not show = %v, want ErrSlackLinkChanged", err)
	}
	if posts := h.slack.posts(); len(posts) != 1 {
		t.Fatalf("last messages = %+v, want none to a link the card did not show", posts)
	}

	out, err := h.svc.UnlinkShown(bg, h.ada.ID, func(l protocol.SlackLink) bool { return l.UserID == "U2" }, "you unlinked it", "the test")
	if err != nil || out.Link.UserID != "U2" || out.LastMessageError != "" {
		t.Fatalf("unlink of the shown link = %+v, %v", out, err)
	}
	if _, err = h.db.GetSlackLink(bg, h.ada.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link after the unlink: %v, want none", err)
	}
}
