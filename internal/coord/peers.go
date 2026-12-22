package coord

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// authorize lets sender open a conversation with target: its owner may
// message, and unless the runs are parent and child or overlap
// on a file, the target's protection and its workspace's steer-others
// setting allow it. Any live run in a workspace sender's owner reaches
// qualifies, in any tree. Callers have checked that target is live and
// reachable.
func (s *Service) authorize(ctx context.Context, method string, sender, target *domain.Run) *protocol.Error {
	owner, reason, err := s.messagingOwner(ctx, sender)
	if err != nil {
		return internalError(method, err)
	}
	if owner == nil {
		return s.deniedPeer(ctx, method, sender.ID, target.ID, reason)
	}
	if s.cfg.Children != nil {
		related, relErr := s.cfg.Children.Related(ctx, sender.ID, target.ID)
		if relErr != nil {
			return internalError(method, relErr)
		}
		if related {
			return nil
		}
	}
	peer, err := s.radar.authorized(ctx, sender.ID, target.ID)
	if err != nil {
		return internalError(method, err)
	}
	if peer.state != "" {
		return nil
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, target.WorkspaceID)
	if err != nil {
		return internalError(method, err)
	}
	if err := checkMessage(owner, ws, target.MemberID, target.Protected, target.ExtraWorkspaces()); err != nil {
		return s.deniedPeer(ctx, method, sender.ID, target.ID, ownerDenial(owner, err))
	}
	return nil
}

// reachable answers a target with a workspace sender's owner cannot reach
// exactly as a session that does not exist, so the family and overlap
// exceptions in authorize never waive access: target's agent can read
// every repo it holds. An owner who is gone is left to authorize, which
// names why.
func (s *Service) reachable(ctx context.Context, method string, sender, target *domain.Run) *protocol.Error {
	owner, err := s.cfg.Store.GetMember(ctx, sender.MemberID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return internalError(method, err)
	}
	actor := permissions.ActorOf(owner)
	for _, ws := range append([]domain.WorkspaceID{target.WorkspaceID}, target.ExtraWorkspaces()...) {
		if !actor.Reaches(ws) {
			return unknownRun(method, target.ID)
		}
	}
	return nil
}

// ownerReaches refuses a run socket call from a run whose owner no longer
// reaches every workspace of the run, its extra repositories' included.
func (s *Service) ownerReaches(ctx context.Context, method string, run *domain.Run) *protocol.Error {
	owner, err := s.cfg.Store.GetMember(ctx, run.MemberID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: the session's owner %s is no longer a member", method, run.MemberID)}
	case err != nil:
		return internalError(method, err)
	}
	actor := permissions.ActorOf(owner)
	for _, ws := range append([]domain.WorkspaceID{run.WorkspaceID}, run.ExtraWorkspaces()...) {
		if !actor.Reaches(ws) {
			return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: the session's owner %s no longer has access to its workspace", method, run.MemberID)}
		}
	}
	return nil
}

// messagingOwner resolves run's owner for every non-reply route. An owner
// who is gone or whom the Message capability refuses outright (a viewer)
// comes back nil with the reason.
func (s *Service) messagingOwner(ctx context.Context, run *domain.Run) (*domain.Member, string, error) {
	owner, err := s.cfg.Store.GetMember(ctx, run.MemberID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Sprintf("its owner %s is no longer a member", run.MemberID), nil
	}
	if err != nil {
		return nil, "", err
	}
	if err := checkMessage(owner, &domain.Workspace{ID: run.WorkspaceID}, "", false, run.ExtraWorkspaces()); err != nil {
		return nil, ownerDenial(owner, err), nil
	}
	return owner, "", nil
}

// statusPeers counts every distinct authorized live workspace peer, even
// when a selector or the display budget leaves it out of the response.
func (s *Service) statusPeers(ctx context.Context, self *domain.Run, lineage []domain.RunID, p protocol.CoordStatusParams) ([]protocol.CoordPeer, int, int, error) {
	if self.Permission == domain.PermissionIsolated {
		return []protocol.CoordPeer{}, 0, 0, nil
	}
	owner, _, err := s.messagingOwner(ctx, self)
	if err != nil || owner == nil {
		return []protocol.CoordPeer{}, 0, 0, err
	}
	// The extra byte lets statusText back up to a valid UTF-8 boundary
	// when a prefix ends part way through a rune.
	taskBytes := protocol.CoordMaxStatusTaskBytes + 1
	if p.Search != "" {
		taskBytes = store.SearchRunSummaries
	} else if !p.Full && p.Peer == "" {
		taskBytes = compactTaskBytes + 1
	}
	live, err := s.cfg.Store.ListLiveRunSummaries(ctx, self.WorkspaceID, taskBytes)
	if err != nil {
		return nil, 0, 0, err
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, self.WorkspaceID)
	if err != nil {
		return nil, 0, 0, err
	}
	radarPeers, err := s.radar.authorizedSet(ctx, self.ID)
	if err != nil {
		return nil, 0, 0, err
	}
	// Preserve the original order for full status. A lineage peer may
	// also have a live overlap; keep its paths under the lineage route.
	routes := make(map[domain.RunID]peerRoute, len(radarPeers)+len(lineage))
	for i, overlap := range radarPeers {
		routes[overlap.run] = peerRoute{state: overlap.state, overlap: &radarPeers[i], order: len(lineage) + i}
	}
	for i, id := range lineage {
		routes[id] = peerRoute{state: protocol.CoordPeerLineage, overlap: routes[id].overlap, order: i}
	}
	actor := permissions.ActorOf(owner)
	reads := s.cfg.CarriedReads.Reads(carry.Viewer{Member: self.MemberID, Run: self.ID})
	var confined bool
	if s.cfg.CarryMail != nil {
		confined, err = s.cfg.CarryMail.Confined(ctx, self.ID)
		if err != nil {
			return nil, 0, 0, err
		}
	}
	selection := newPeerSelection(p, len(live))
	total := 0
runs:
	for _, r := range live {
		if r.ID == self.ID {
			continue
		}
		for _, extra := range r.Extras {
			if !actor.Reaches(extra) {
				continue runs
			}
		}
		route, related := routes[r.ID]
		if !related {
			if checkMessage(owner, ws, r.MemberID, r.Protected, nil) != nil {
				continue
			}
			route = peerRoute{state: protocol.CoordPeerWorkspace, order: len(lineage) + len(radarPeers)}
		}
		if confined {
			allowed, cerr := s.cfg.CarryMail.Confined(ctx, r.ID)
			if cerr != nil {
				return nil, 0, 0, cerr
			}
			if !allowed {
				continue
			}
		}
		total++
		selection.consider(ctx, s, self.WorkspaceID, reads, r, route)
	}
	if len(selection.best) == 0 {
		return []protocol.CoordPeer{}, total, 0, nil
	}
	sent, err := s.cfg.Mail.LastSentRunMessages(ctx, self.ID)
	if err != nil {
		return nil, 0, 0, err
	}
	peers := make([]protocol.CoordPeer, 0, len(selection.best))
	for _, hit := range selection.best {
		r := hit.run
		peer := protocol.CoordPeer{
			RunID: string(r.ID), MemberID: string(r.MemberID), State: hit.state,
			Activity: string(r.Activity), RunStatus: string(r.Status), Match: hit.match,
		}
		if r.Untasked {
			peer.Task, peer.TaskRedacted = reads.Title(ctx, r.ID, r.Task)
		} else {
			peer.Task, peer.TaskRedacted = reads.Task(ctx, r.Parent, r.Task)
		}
		if !peer.TaskRedacted {
			peer.TaskBytes = r.TaskBytes
		}
		detailed := p.Full || p.Peer != ""
		if detailed {
			peer.Task, _, _ = boundStatusText(peer.Task)
			peer.TaskTruncated = peer.TaskBytes > protocol.CoordMaxStatusTaskBytes
			peer.Reason, peer.ReasonRedacted = reads.Reason(ctx, r.ID, r.Reason, r.Activity)
			peer.Reason, _, peer.ReasonTruncated = boundStatusText(peer.Reason)
			if s.cfg.Waits != nil {
				peer.Wait, _, _ = boundStatusText(reads.Wait(ctx, r.ID, s.cfg.Waits.Wait(r.ID, r.Activity)).Text(time.Now()))
			}
		} else {
			peer.Task = compactTask(peer.Task)
			peer.TaskTruncated = peer.TaskBytes > compactTaskBytes
		}
		if hit.overlap != nil && reads.Line(ctx, r.ID) == "" {
			files := hit.overlap.files
			if !detailed && len(files) > 2 {
				peer.Files, _, _ = boundStatusFiles(files[:2])
				peer.FileTotal, peer.FilesTruncated = len(files), true
			} else {
				peer.Files, peer.FileTotal, peer.FilesTruncated = boundStatusFiles(files)
			}
		}
		if hit.state == protocol.CoordPeerGrace {
			peer.ExpiresAt = hit.overlap.expiry.UTC().Format(time.RFC3339)
		}
		if m := sent[r.ID]; m != nil {
			last := &protocol.CoordSentMessage{
				MessageID: m.ID, State: protocol.CoordSentStateSent, CreatedAt: m.CreatedAt.UTC().Format(time.RFC3339),
			}
			if held, heldErr := s.heldChild(ctx, r.ID); heldErr != nil {
				return nil, 0, 0, heldErr
			} else if held {
				last.State = protocol.CoordSentStateHeld
			}
			if m.DeliveredAt != nil {
				last.State, last.DeliveredAt = protocol.CoordSentStateDelivered, m.DeliveredAt.UTC().Format(time.RFC3339)
			}
			if m.RetiredAt != nil {
				last.State = protocol.CoordSentStateRetired
			}
			if m.AckedAt != nil {
				last.State, last.AckedAt = protocol.CoordSentStateAcked, m.AckedAt.UTC().Format(time.RFC3339)
			}
			peer.LastSent = last
		}
		peers = append(peers, peer)
	}
	return peers, total, selection.matches, nil
}

func checkMessage(owner *domain.Member, ws *domain.Workspace, targetOwner domain.MemberID, protected bool, extra []domain.WorkspaceID) error {
	return permissions.Check(permissions.Message,
		permissions.ActorOf(owner),
		permissions.Target{Workspace: ws.ID, Extra: extra, Owner: targetOwner, Protected: protected, SteerOthers: ws.SteerOthers})
}

func ownerDenial(owner *domain.Member, err error) string {
	return fmt.Sprintf("member %s (%s) may not message it: %s",
		owner.ID, owner.Role, strings.TrimPrefix(err.Error(), permissions.ErrDenied.Error()+": "))
}

func (s *Service) deniedPeer(ctx context.Context, method string, from, to domain.RunID, reason string) *protocol.Error {
	return &protocol.Error{
		Code: protocol.CodeDenied,
		Message: fmt.Sprintf("%s: session %s is not an authorized peer of session %s: %s; "+
			"run `%s status --full` to list up to 32 sessions it can message", method, to, from, reason, s.cli(ctx, from)),
	}
}

func (s *Service) cli(ctx context.Context, run domain.RunID) string {
	if s.cfg.CLI == nil {
		return coordhooks.OldCLI
	}
	return s.cfg.CLI(ctx, run)
}
