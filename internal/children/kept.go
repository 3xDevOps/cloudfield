package children

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// noticeKept tells each open parent once of the checkouts the server keeps
// of a subsession that ended, those kept before this server started too.
func (s *Service) noticeKept(ctx context.Context) error {
	rows, err := s.cfg.Store.KeptUntoldParents(ctx)
	if err != nil {
		return err
	}
	for len(rows) > 0 {
		n := 1
		for n < len(rows) && rows[n].Run == rows[0].Run {
			n++
		}
		kept := rows[:n]
		rows = rows[n:]
		c, err := s.cfg.Store.GetChild(ctx, kept[0].Run)
		if err != nil {
			return err
		}
		run, err := s.cfg.Store.GetRun(ctx, c.RunID)
		if err != nil {
			return err
		}
		// The end tells a checkout kept again after a resume apart, and a
		// resend after a failed stamp is a no-op.
		key := "child-kept:" + string(c.RunID)
		if run.FinishedAt != nil {
			key += ":" + run.FinishedAt.UTC().Format(time.RFC3339Nano)
		}
		keys := make([]domain.RunID, len(kept))
		for i, row := range kept {
			keys[i] = row.Key
			key += ":" + string(row.Key)
		}
		// A discard deletes every kept checkout of the subsession, so the
		// notice names those the parent was told of before too.
		all, err := s.cfg.Store.ListPublishRefusals(ctx, c.RunID)
		if err != nil {
			return err
		}
		all = slices.DeleteFunc(all, func(r domain.PublishRefusal) bool { return r.Outcome != domain.PublishCheckoutKept })
		if err = s.mailTo(ctx, c.RunID, c.ParentRunID, s.keptNotice(ctx, c, all), "child-kept:"+digest(key), true); err != nil && !errors.Is(err, store.ErrIdempotencyConflict) {
			continue
		}
		if err = s.cfg.Store.TellKeptParent(ctx, c.RunID, keys, s.cfg.Now()); err != nil {
			return err
		}
	}
	return nil
}

// keptNotice puts the command before the reasons, which can pass the
// mailbox's body limit.
func (s *Service) keptNotice(ctx context.Context, c *domain.ChildReservation, kept []domain.PublishRefusal) string {
	cli := s.cfg.Runs.RunCLI(ctx, c.ParentRunID)
	var b strings.Builder
	if !slices.ContainsFunc(kept, func(r domain.PublishRefusal) bool { return !strings.HasPrefix(r.Failure, domain.KeptIgnored) }) {
		fmt.Fprintf(&b, "Subsession %s (%s) reported success and ended. All its commits are on a branch. Cloudfield removed its sandbox and keeps its checkout for the files git ignores.", c.RunID, c.Purpose)
		fmt.Fprintf(&b, "\nA message opens it again in the same conversation, with those files: %s send --to %s --body <text>", cli, c.RunID)
		fmt.Fprintf(&b, "\nTo delete the checkout with those files, which cannot be undone: %s subsession discard --run-id %s", cli, c.RunID)
		for _, row := range kept {
			fmt.Fprintf(&b, "\nBranch %s, %s: %s", row.Branch, keptSize(row), row.Failure)
		}
		return b.String()
	}
	fmt.Fprintf(&b, "Cloudfield keeps the checkout of your subsession %s (%s), which ended: it holds work no branch has.", c.RunID, c.Purpose)
	fmt.Fprintf(&b, "\nTo delete the checkout with that work, which cannot be undone: %s subsession discard --run-id %s", cli, c.RunID)
	b.WriteString("\nIf the work matters, leave it: Cloudfield keeps the checkout, and asks your session's owner about it once your session ends. They can resume the subsession to save the work.")
	for _, row := range kept {
		fmt.Fprintf(&b, "\nBranch %s, %s: %s", row.Branch, keptSize(row), row.Failure)
	}
	return b.String()
}

func keptSize(row domain.PublishRefusal) string {
	if n := row.CheckoutBytes(); n != nil {
		return protocol.ByteSize(*n) + " on the server"
	}
	return "size not measured"
}
