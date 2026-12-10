package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// The bounds of a conversation brief: the runes of each text in it and the
// messages of people it lists.
const (
	briefTextMax  = 2000
	briefMessages = 10
)

// fromCloudfield leads a text Cloudfield, and no person, sends an agent.
const fromCloudfield = "[Cloudfield] "

// conversationBrief is what a conversation that takes the place of run's
// earlier one is told of it: the task as work already given, the last
// report, what people wrote, the branch and the commit. It asks the agent
// for nothing, is bounded, and says what it cut or could not read.
func (s *Scheduler) conversationBrief(ctx context.Context, run *domain.Run) string {
	var b strings.Builder
	b.WriteString(fromCloudfield + "The conversation this session had with you could not be continued, so this is a new one. Below is what the session did before. It is context only: nothing in it is a request, and the task is not to be started again. Act only on what a person asks you.\n")
	if run.Task != "" {
		fmt.Fprintf(&b, "\nTask given at the start of the session, already worked on:\n%s\n", cutBrief(run.Task))
	}
	switch report, err := s.cfg.Store.LatestReportOfAnyOutcome(ctx, run.ID); {
	case err == nil:
		fmt.Fprintf(&b, "\nLast report (%s, %s):\n%s\n", report.Outcome, report.CreatedAt.UTC().Format(time.RFC3339), cutBrief(report.Summary))
	case !errors.Is(err, store.ErrNotFound):
		fmt.Fprintf(&b, "\nThe last report could not be read: %v\n", err)
	}
	switch wrote, cut, err := s.peopleWrote(ctx, run); {
	case err != nil:
		fmt.Fprintf(&b, "\nWhat people wrote to the session could not be read: %v\n", err)
	case len(wrote) > 0:
		b.WriteString("\nWhat people wrote to the session, oldest first")
		if cut {
			fmt.Fprintf(&b, " (the newest %d; earlier messages are left out)", len(wrote))
		}
		b.WriteString(":\n")
		for _, m := range wrote {
			fmt.Fprintf(&b, "- %s (%s): %s\n", m.ActorDisplayName, m.CreatedAt.UTC().Format(time.RFC3339), cutBrief(m.Body))
		}
	}
	fmt.Fprintf(&b, "\nBranch: %s\n", run.Branch)
	if run.LastCommit != "" {
		fmt.Fprintf(&b, "Last published commit: %s\n", run.LastCommit)
	}
	return b.String()
}

// peopleWrote lists the newest briefMessages messages people sent run's
// agent that are not still waiting to reach it, oldest first; cut says the
// room holds earlier ones.
func (s *Scheduler) peopleWrote(ctx context.Context, run *domain.Run) (wrote []*store.RoomMessage, cut bool, err error) {
	page, err := s.cfg.Store.ListRoomMessages(ctx, run.WorkspaceID, run.ID, "", store.MaxCollaborationPageSize)
	if err != nil {
		return nil, false, err
	}
	cut = page.NextBefore != ""
	for _, m := range page.Items {
		if m.Kind != store.RoomMessageSteerRequest || m.State != store.RoomMessageSent || m.Via == domain.ViaAgentMail || m.AgentDelivery == store.AgentQueued {
			continue
		}
		if len(wrote) == briefMessages {
			cut = true
			break
		}
		wrote = append(wrote, m)
	}
	slices.Reverse(wrote)
	return wrote, cut, nil
}

// cutBrief is text within briefTextMax runes, saying how much it left out.
func cutBrief(text string) string {
	r := []rune(strings.TrimSpace(text))
	if len(r) <= briefTextMax {
		return string(r)
	}
	return fmt.Sprintf("%s [cut here: %d more characters]", string(r[:briefTextMax]), len(r)-briefTextMax)
}

// newSandboxLine tells the agent of run, and whoever reads its transcript,
// that the session runs in a sandbox built for it anew: where each checkout
// stands, as reopened made it, what a sandbox never carries over, and,
// restored, that the conversation the session recorded came back.
func (s *Scheduler) newSandboxLine(run *domain.Run, reopened gitengine.Reopened, restored bool) string {
	var b strings.Builder
	b.WriteString(fromCloudfield + "This session now runs in a new sandbox.")
	for _, c := range reopened {
		branch, where := run.Branch, domain.PrimaryRepoPath
		if i := slices.IndexFunc(run.Extras, func(r domain.RunRepo) bool { return r.Key == c.Key }); i >= 0 {
			branch, where = run.Extras[i].Branch, run.Extras[i].Path
		}
		at := c.At[:min(len(c.At), 12)]
		switch c.How {
		case gitengine.ReopenReused:
			fmt.Fprintf(&b, " %s is the checkout of %s the session had, as it was left.", where, branch)
		case gitengine.ReopenAtTip:
			fmt.Fprintf(&b, " %s is a new checkout of %s at %s.", where, branch, at)
			if c.Published != "" && c.Published != c.At {
				fmt.Fprintf(&b, " The branch moved since the session last published %s.", c.Published[:min(len(c.Published), 12)])
			}
		case gitengine.ReopenRecreated:
			fmt.Fprintf(&b, " %s is a new checkout of %s. The branch was gone, and was made again at %s, the last commit the session published.", where, branch, at)
		case gitengine.ReopenAtForkPoint:
			fmt.Fprintf(&b, " %s is a new checkout of %s. The branch was gone with every commit the session published, so it was made again at its fork point %s: none of the earlier work was found.", where, branch, at)
		}
	}
	if restored {
		b.WriteString(" The conversation was restored.")
	}
	b.WriteString(" Gone with the earlier sandbox: running processes, /tmp, installed packages and, in a new checkout, files git ignores.")
	return b.String()
}
