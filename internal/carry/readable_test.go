package carry_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type unreadableMarks struct{ store.CarryStore }

func (unreadableMarks) WroteCarried(context.Context, domain.RunID) (bool, error) {
	return false, errors.New("disk I/O error")
}

func TestReadableIsTheTreeAndItsOwner(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root, outside := f.run(t, f.owner.ID), f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		reader carry.Viewer
		run    domain.RunID
		want   bool
	}{
		{"the owner", carry.Viewer{Member: f.owner.ID}, root.ID, true},
		{"another member", carry.Viewer{Member: f.other.ID}, root.ID, false},
		{"a session of the tree", carry.Viewer{Member: f.owner.ID, Run: root.ID}, root.ID, true},
		{"the owner's session outside the tree", carry.Viewer{Member: f.owner.ID, Run: outside.ID}, root.ID, false},
		{"another member, of a tree nobody carries", carry.Viewer{Member: f.other.ID}, outside.ID, true},
	} {
		if got := f.svc.Readable(ctx, c.reader, c.run); got != c.want {
			t.Errorf("%s reads = %v, want %v", c.name, got, c.want)
		}
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	if got, hidden := f.svc.Reads(carry.Viewer{Member: f.other.ID}).Text(ctx, root.ID, "a summary"); got != line || !hidden {
		t.Errorf("another member reads %q (hidden %v), want %q", got, hidden, line)
	}
	unread := carry.NewService(unreadableMarks{f.db}, &carrytest.Marks{}, nil)
	if unread.Readable(ctx, carry.Viewer{Member: f.owner.ID}, outside.ID) {
		t.Error("a failed read of the mark lets the text be read")
	}
}

func TestSessionReasonIsTextTheSessionWrote(t *testing.T) {
	for _, c := range []struct {
		reason   string
		activity domain.RunActivity
		want     bool
	}{
		{"blocked: the tests need a database", "", true},
		{"needs input: which branch?", domain.ActivityNeedsYou, true},
		{"agent: reading the logs", "", true},
		{"You've hit your limit", "", true},
		{"no update for 15m: waiting for the deploy", "", true},
		{"a summary", domain.ActivityAnswered, true},
		{"no update for 15m", "", false},
		{domain.ReportedSuccessReason, "", false},
		{"Usage limit reached on Ada's account; ", "", false},
		{"turn ended without a report", domain.ActivityWaiting, false},
	} {
		if got := carry.SessionReason(c.reason, c.activity); got != c.want {
			t.Errorf("SessionReason(%q, %q) = %v, want %v", c.reason, c.activity, got, c.want)
		}
	}
}
