package push

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const ConnectorsLink = "/?page=settings&id=connectors"

// The clock alone can end a grant, even when no client calls the server.
func (s *Service) watchConnectors(ctx context.Context) {
	tick := time.NewTicker(retry)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.sendConnectorNotices(ctx)
		}
	}
}

func (s *Service) sendConnectorNotices(ctx context.Context) {
	pending, err := s.store.PendingConnectorNotices(ctx, s.now())
	if err != nil {
		slog.Warn("push: list connector notices", "error", err)
		return
	}
	for _, n := range pending {
		if ctx.Err() != nil {
			return
		}
		now := s.now()
		if s.freeAt(n.Member).After(now) {
			continue
		}
		prefs, err := s.store.GetNotifyPrefs(ctx, n.Member)
		if err != nil {
			slog.Warn("push: read connector notice preferences", "error", err)
			continue
		}
		if _, quiet := QuietUntil(prefs, now); quiet {
			continue
		}
		notice := Notice{Title: "MCP connector", Body: "One MCP connection signed out. Check MCP connectors.", URL: ConnectorsLink}
		if !n.SignedOut {
			notice.Title = "Cloudfield"
			notice.Body = "One MCP connection expires on " + n.At.UTC().Format("2006-01-02 15:04 UTC") + "."
		}
		if !n.PushDone {
			s.sendConnectorNotice(ctx, n, notice, true, prefs.Push)
		}
		if !n.SinkDone {
			s.sendConnectorNotice(ctx, n, notice, false, true)
		}
	}
}

// Each channel claims the original deadline separately, so a slow or
// unavailable destination cannot repeat the other one's delivery.
func (s *Service) sendConnectorNotice(ctx context.Context, n *store.ConnectorNotice, notice Notice, push, enabled bool) {
	claimed, err := s.store.SetConnectorNoticeDone(ctx, n, push, true, s.now())
	if err != nil {
		slog.Warn("push: claim connector notice", "error", err)
		return
	}
	if !claimed || !enabled {
		return
	}
	var again bool
	if push {
		results, sendErr := s.Deliver(ctx, n.Member, Message{Title: notice.Title, Body: notice.Body, URL: notice.URL, Topic: "connector:" + n.ID, Notice: true})
		refused := deviceErrors(results)
		if refused != nil || sendErr != nil {
			// A provider's response can name the subscription.
			slog.Warn("push: connector notice not delivered to every device")
		}
		again = sendErr != nil || failed(results, sendErr) && errors.As(refused, new(busy)) && !errors.As(refused, new(unsure))
	} else {
		err = s.sink.Notice(ctx, n.Member, notice)
		if err != nil && !errors.Is(err, ErrNoRecipient) {
			again = !errors.As(err, new(Final))
			slog.Warn("push: connector notice not delivered to the linked account", "retry", again)
		}
	}
	if again {
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err = s.store.SetConnectorNoticeDone(release, n, push, false, s.now()); err != nil {
			slog.Warn("push: release connector notice for retry", "error", err)
		}
	}
}
