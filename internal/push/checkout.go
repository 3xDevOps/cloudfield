package push

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// refusedEvery is how often a refusal of a session's checkout is pushed at
// most, whichever of its repositories it stops.
const refusedEvery = time.Hour

// refusedTooLong is a refused checkout's push when its reason would be cut:
// a cut one can lose what to do.
const refusedTooLong = "Diff not current: open the session's Changes tab to see what to do."

// checkoutNeed announces a refusal that stops a live session's diff.
func (s *Service) checkoutNeed(ctx context.Context, run *domain.Run) (*need, error) {
	refused, ok, err := s.store.CheckoutRefusal(ctx, run.ID)
	if err != nil || !ok {
		return nil, err
	}
	return &need{
		key: fmt.Sprintf("refused:%s:%d", refused.Key, refused.Since.UnixNano()), body: RefusedBody(refused.Error, refused.Reported), since: refused.Since,
		told: refused.Told, quietUntil: refused.LastPushed.Add(refusedEvery),
		stamp: func(ctx context.Context, at time.Time) error {
			return s.store.TellCheckoutRefusal(ctx, run.ID, refused.Key, refused.Since, at)
		},
	}, nil
}

// needClass is the start of a need's key that its member and kind share,
// such as "<member>|refused:".
func needClass(key string) string {
	member, rest, _ := strings.Cut(key, "|")
	kind, _, _ := strings.Cut(rest, ":")
	return member + "|" + kind + ":"
}

// RefusedReason words a diff a refusal of its checkout's objects stopped,
// as Needs you and a push give it: the server's error, then a session VM's
// own, marked as the session's (SessionReported in the dashboard).
func RefusedReason(reason, reported string) string {
	reason = "Diff not current: " + reason
	if reported != "" {
		reason += " Reported by the session: " + reported
	}
	return reason
}

// RefusedBody is the push of a diff a refusal of its checkout's objects
// stopped: RefusedReason whole when it fits a push, else the session VM's
// own words alone, which say what to do, still marked as the session's;
// else refusedTooLong.
func RefusedBody(reason, reported string) string {
	body := RefusedReason(reason, reported)
	if utf8.RuneCountInString(body) > maxBodyRunes && reported != "" {
		body = "Diff not current: Reported by the session: " + reported
	}
	if utf8.RuneCountInString(body) > maxBodyRunes {
		return refusedTooLong
	}
	return body
}

// lineBody is n's body as one line of a grouped or digest push: a
// refusal's whole, or refusedTooLong where that line would cut it.
func lineBody(n *need) string {
	if _, kind, _ := strings.Cut(n.key, "|"); strings.HasPrefix(kind, "refused:") && utf8.RuneCountInString(plain(n.body)) > digestBodyRunes {
		return refusedTooLong
	}
	return n.body
}

// untold wakes the watcher of each session with an untold refusal after
// the scheduler reconciles runs on restart.
func (s *Service) untold(ctx context.Context) {
	if s.recovered != nil {
		select {
		case <-ctx.Done():
			return
		case <-s.recovered:
		}
	}
	runs, err := s.store.UntoldCheckouts(ctx)
	if err != nil {
		slog.Warn("push: list untold checkout refusals", "error", err)
		return
	}
	for _, id := range runs {
		if n, _, err := s.read(ctx, id); err != nil {
			slog.Warn("push: read a session with an untold checkout refusal", "run", id, "error", err)
		} else if n != nil && n.stamp != nil {
			s.changed(ctx, id)
		}
	}
}
