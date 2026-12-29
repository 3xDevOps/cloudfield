package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodMemberAllowForNow, (*Server).memberAllowForNow)
	registerGuarded(protocol.MethodServerAllowForNow, permissions.ServerAdmin, nil, (*Server).serverAllowForNow)
}

func (s *Server) memberAllowForNow(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeLaunchParams[protocol.MemberAllowForNowParams](raw)
	if perr != nil {
		return nil, perr
	}
	client, perr := autoAllowClient(ctx, protocol.MethodMemberAllowForNow, p.Client)
	if perr != nil {
		return nil, perr
	}
	var hours int
	switch p.State {
	case "":
		if p.Hours != nil || p.Was != "" || p.Confirm {
			return nil, invalidParams("specify state on or off to change Allow for now")
		}
	case protocol.AutoAllowOn:
		if !p.Confirm {
			return nil, invalidParams("confirm that eligible tool requests across all your open and new sessions can run without asking, including those set to Ask")
		}
		hours = 8
		if p.Hours != nil {
			hours = *p.Hours
		}
		if hours != 1 && hours != 8 && hours != 24 {
			return nil, invalidParams("hours must be 1, 8 or 24")
		}
		if client == domain.AutoAllowClientConnector && (p.Hours == nil || hours > 8) {
			return nil, invalidParams("a connector must specify 1 or 8 hours to enable Allow for now")
		}
	case protocol.AutoAllowOff:
		if p.Hours != nil {
			return nil, invalidParams("hours applies only to state on")
		}
	default:
		return nil, invalidParams("state must be on or off")
	}
	// Keep the session owner stable while reading pending inputs.
	if err := s.authorizationMu.LockContext(ctx); err != nil {
		return nil, rpcError(err)
	}
	defer s.authorizationMu.Unlock()
	if p.State == "" {
		return s.allowForNowResult(ctx, member, "")
	}
	if p.State == protocol.AutoAllowOn {
		if err := checkIn(ctx, s.cfg.Store, member, permissions.Launch, ""); err != nil {
			return nil, rpcError(err)
		}
	}
	if _, err := s.cfg.Store.SetAllowForNow(ctx, member, store.AllowForNowChange{Was: p.Was, Client: client, Hours: hours}); err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return s.allowForNowResult(context.WithoutCancel(ctx), member, p.State)
}

func (s *Server) serverAllowForNow(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeLaunchParams[protocol.ServerAllowForNowParams](raw)
	if perr != nil {
		return nil, perr
	}
	if _, perr = autoAllowClient(ctx, protocol.MethodServerAllowForNow, p.Client); perr != nil {
		return nil, perr
	}
	if p.Denied == nil || !p.Confirm {
		return nil, invalidParams("a server policy change requires denied and confirm true")
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if err := checkIn(ctx, s.cfg.Store, member, permissions.ServerAdmin, ""); err != nil {
		return nil, rpcError(err)
	}
	ended, err := s.cfg.Store.SetAllowForNow(ctx, member, store.AllowForNowChange{Was: p.Was, Denied: p.Denied})
	if err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	ctx = context.WithoutCancel(ctx)
	var noteErr error
	for _, r := range ended {
		noteErr = errors.Join(noteErr, s.noteAutoAllow(ctx, r, member, "turned off temporary Always allow by disabling Allow for now on this server"))
	}
	if noteErr != nil {
		return nil, rpcError(fmt.Errorf("Allow for now disabled on this server but %w", noteErr))
	}
	return s.allowForNowResult(ctx, member, "")
}

func wireAllowForNow(by domain.MemberID, start, end time.Time, client string) *protocol.AllowForNow {
	return &protocol.AllowForNow{SetBy: string(by), SetAt: start.Format(time.RFC3339Nano), ExpiresAt: end.Format(time.RFC3339Nano), Client: client}
}

func (s *Server) allowForNowResult(ctx context.Context, member domain.MemberID, change string) (any, *protocol.Error) {
	if change == protocol.AutoAllowOn {
		all, err := s.cfg.Store.AllowForNowReviewCandidates(ctx, member)
		if err != nil {
			return nil, rpcError(err)
		}
		if err = scheduler.EndLostAutoAllowOn(ctx, s.cfg.Store, s.cfg.Bus, all); err != nil {
			return nil, rpcError(err)
		}
	}
	ids, err := s.cfg.Store.AllowForNowCandidates(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	a, err := s.cfg.Store.MemberAllowForNow(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	out := protocol.AllowForNowResult{Active: a.Active(), Denied: a.Denied, Revision: a.Revision, Now: a.Now.Format(time.RFC3339Nano)}
	message := "turned off temporary Always allow"
	if out.Active {
		out.AllowForNow = wireAllowForNow(member, a.SetAt, a.ExpiresAt, a.Client)
		out.Hours = int(a.ExpiresAt.Sub(a.SetAt) / time.Hour)
		message = fmt.Sprintf("turned on temporary Always allow until %s (from the %s)", out.ExpiresAt, clientWord(a.Client))
	}
	var noteErr error
	for _, id := range ids {
		if err = scheduler.ChooserMaySteer(ctx, s.cfg.Store, member, id); err != nil {
			if errors.Is(err, permissions.ErrDenied) || errors.Is(err, permissions.ErrNoAccess) || errors.Is(err, store.ErrNotFound) {
				continue
			}
			return nil, rpcError(err)
		}
		otherController := false
		if s.cfg.Control != nil {
			holder, held := s.cfg.Control.Status(string(id))
			otherController = held && holder.MemberID != member
		}
		if !otherController {
			out.Sessions++
			if s.cfg.Runs != nil {
				for _, in := range s.cfg.Runs.PendingInputs(id) {
					if in.For == member || in.For == "" && in.SessionID != domain.CarrySessionID {
						out.Pending++
					}
				}
			}
		}
		if change != "" {
			r, getErr := s.cfg.Store.GetRun(ctx, id)
			if getErr != nil {
				return nil, rpcError(getErr)
			}
			note := message
			if otherController && out.Active {
				note += ". Requests still wait while another member has control"
			}
			noteErr = errors.Join(noteErr, s.noteAutoAllow(ctx, r, member, note))
		}
	}
	if noteErr != nil {
		return nil, rpcError(fmt.Errorf("Allow for now changed but %w", noteErr))
	}
	return out, nil
}
