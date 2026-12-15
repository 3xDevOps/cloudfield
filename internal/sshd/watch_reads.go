package sshd

import (
	"context"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// carriedWatches is out, a watch method's answer, as reads reads it: a
// watch of a run a carried session outside the reader's tree runs reads
// that session's title as carry.Reads.Title reads it, and the line in
// place of what its last check read and its notices' bodies.
func carriedWatches(ctx context.Context, reads *carry.Reads, out any) any {
	if reads == nil {
		return out
	}
	switch o := out.(type) {
	case protocol.WatchResult:
		if title, from, ok := carriedWatch(ctx, reads, &o.Watch, nil); ok && from != "" {
			o.Receipt = strings.ReplaceAll(o.Receipt, from, title)
		}
		return o
	case protocol.WatchListResult:
		for i := range o.Watches {
			carriedWatch(ctx, reads, &o.Watches[i], nil)
		}
		return o
	case protocol.WatchGetResult:
		carriedWatch(ctx, reads, &o.Watch, o.Notifications)
		return o
	}
	return out
}

// carriedWatch rewrites w and notes, its notifications, in place when reads
// reads the line for its run, and returns the title it reads, the title it
// replaced and whether it did.
func carriedWatch(ctx context.Context, reads *carry.Reads, w *protocol.Watch, notes []protocol.WatchNotification) (string, string, bool) {
	if w.Target.Kind != protocol.WatchTargetRun {
		return "", "", false
	}
	run := domain.RunID(w.Target.RunID)
	line := reads.Line(ctx, run)
	if line == "" {
		return "", "", false
	}
	from := w.TargetTitle
	title, _ := reads.Title(ctx, run, from)
	w.TargetTitle = title
	if w.Observed.Summary != "" {
		w.Observed.Summary = line
	}
	if w.Observed.Need != "" {
		w.Observed.Need = line
	}
	note := func(n *protocol.WatchNotification) {
		if from != "" {
			n.Title = strings.ReplaceAll(n.Title, from, title)
		}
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
	return title, from, true
}
