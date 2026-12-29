package sshd

import (
	"context"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// carriedWatches is out, a watch method's answer, as reads reads it: a
// watch of a run a carried session outside the reader's tree runs, or of
// a pull request such a session recorded, reads its title and its
// notices' titles as carry.Reads reads that session's title, and the line
// in place of what its last check read and its notices' bodies.
func carriedWatches(ctx context.Context, reads *carry.Reads, st store.Store, out any) (any, error) {
	if reads == nil {
		return out, nil
	}
	switch o := out.(type) {
	case protocol.WatchResult:
		title, from, ok, err := carriedWatch(ctx, reads, st, &o.Watch, nil)
		if ok && from != "" {
			o.Receipt = strings.ReplaceAll(o.Receipt, from, title)
		}
		return o, err
	case protocol.WatchListResult:
		for i := range o.Watches {
			if _, _, _, err := carriedWatch(ctx, reads, st, &o.Watches[i], nil); err != nil {
				return nil, err
			}
		}
		return o, nil
	case protocol.WatchGetResult:
		_, _, _, err := carriedWatch(ctx, reads, st, &o.Watch, o.Notifications)
		return o, err
	}
	return out, nil
}

// carriedWatch rewrites w and notes, its notifications, in place when reads
// reads the line for the session behind its target (watchedSession), and
// returns the title it reads, the title it replaced and whether it did.
func carriedWatch(ctx context.Context, reads *carry.Reads, st store.Store, w *protocol.Watch, notes []protocol.WatchNotification) (string, string, bool, error) {
	run, line, err := watchedSession(ctx, reads, st, w.Target)
	if line == "" || err != nil {
		return "", "", false, err
	}
	read := func(title string) string {
		if w.Target.Kind == protocol.WatchTargetRun {
			title, _ = reads.Title(ctx, run, title)
			return title
		}
		return reads.Name(ctx, run)
	}
	from := w.TargetTitle
	title := read(from)
	w.TargetTitle = title
	if w.Observed.Summary != "" {
		w.Observed.Summary = line
	}
	if w.Observed.Need != "" {
		w.Observed.Need = line
	}
	note := func(n *protocol.WatchNotification) {
		n.Title = read(n.Title)
		if n.Body != "" {
			n.Body = line
		}
	}
	if w.LastNotification != nil {
		n := *w.LastNotification
		note(&n)
		w.LastNotification = &n
	}
	for i := range notes {
		note(&notes[i])
	}
	return title, from, true, nil
}

// watchedSession is the session behind target whose text reads reads as
// the line, and that line; "" when it reads it. A pull request's is the
// first session that recorded it whose text reads does not read.
func watchedSession(ctx context.Context, reads *carry.Reads, st store.Store, target protocol.WatchTarget) (domain.RunID, string, error) {
	switch target.Kind {
	case protocol.WatchTargetRun:
		run := domain.RunID(target.RunID)
		return run, reads.Line(ctx, run), nil
	case protocol.WatchTargetPR:
		runs, err := st.PullRequestRuns(ctx, target.Repo, target.Number)
		if err != nil {
			return "", "", err
		}
		for _, run := range runs {
			if line := reads.Line(ctx, run); line != "" {
				return run, line, nil
			}
		}
	}
	return "", "", nil
}
