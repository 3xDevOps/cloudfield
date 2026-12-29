package sshd

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestConnectionReviewLastReviewerLeavesBeforeCommit(t *testing.T) {
	for _, change := range []string{"participation", "settings"} {
		t.Run(change, func(t *testing.T) {
			e, _, c, tool := connectionFixture(t)
			_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
			ctx, p := connectionReader(t, e, reader.ID, c, tool)
			requested := make(chan struct{}, 1)
			e.srv.cfg.Services.Connections.ReviewRequested = requested
			p["consent"] = true
			before, memberErr := e.db.GetConnectionMember(ctx, reader.ID, c.ID, c.Generation)
			if memberErr != nil {
				t.Fatal(memberErr)
			}
			changed := false
			e.srv.cfg.ConnectionAccess = func(ctx context.Context, id domain.MemberID) bool {
				if id == reader.ID {
					current, err := e.db.GetConnectionMember(ctx, reader.ID, c.ID, c.Generation)
					if err != nil {
						t.Fatal(err)
					}
					if current.ListRevision > before.ListRevision {
						changed = true
					}
					return true
				}
				if id != e.member.ID {
					return false
				}
				if change == "participation" {
					return !changed
				}
				if err := e.db.PutAssistantSettings(ctx, id, store.AssistantSettings{Off: true}); err != nil {
					t.Fatal(err)
				}
				return true
			}
			_, perr := connectionRPC(t, e, ctx, reader.ID, protocol.MethodConnectionReviewRequest, p)
			if !changed || perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(string(perr.Data), `"alternative"`) {
				t.Fatalf("expected another connection after the final requester check: %v", perr)
			}
			own, err := e.db.ListOwnConnectionReviewRequests(ctx, reader.ID)
			if err != nil || len(own) != 0 || len(requested) != 0 {
				t.Fatalf("shared %d requests: %v", len(own), err)
			}
		})
	}
}

func TestConnectionReviewSignalsExpiryAfterCommit(t *testing.T) {
	e, _, c, tool := connectionFixture(t)
	_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
	ctx, p := connectionReader(t, e, reader.ID, c, tool)
	p["consent"] = true
	requested := make(chan struct{}, 1)
	e.srv.cfg.Services.Connections.ReviewRequested = requested
	for range 2 {
		if _, perr := connectionRPC(t, e, ctx, reader.ID, protocol.MethodConnectionReviewRequest, p); perr != nil {
			t.Fatal(perr)
		}
		if len(requested) != 1 {
			t.Fatal("expected a pending expiry check")
		}
	}
}

func TestConnectionReviewRequesterLeavesDuringReviewerSelection(t *testing.T) {
	e, _, c, tool := connectionFixture(t)
	_, reader := addMember(t, e, "reader", domain.RoleCollaborator, false)
	ctx, p := connectionReader(t, e, reader.ID, c, tool)
	p["consent"] = true
	requested := make(chan struct{}, 1)
	e.srv.cfg.Services.Connections.ReviewRequested = requested
	participating := true
	e.srv.cfg.ConnectionAccess = func(_ context.Context, id domain.MemberID) bool {
		if id == e.member.ID {
			participating = false
			return true
		}
		return id == reader.ID && participating
	}
	_, perr := connectionRPC(t, e, ctx, reader.ID, protocol.MethodConnectionReviewRequest, p)
	own, err := e.db.ListOwnConnectionReviewRequests(ctx, reader.ID)
	if participating || perr == nil || err != nil || len(own) != 0 || len(requested) != 0 {
		t.Fatalf("sharing after participation changed: %v %v %d %d", perr, err, len(own), len(requested))
	}
}
