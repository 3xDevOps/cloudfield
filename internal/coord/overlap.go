package coord

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Bound all pair checks together, not per peer. In particular an overlap
// must never hold up a mail wake for the length of an entire workspace scan.
const comparisonBudget = 500 * time.Millisecond

// Enhanced mail starts idle turns only. Offer overlap notices independently
// of mail on the per-session sweep, and only to a turn already in flight.
func (s *Service) steerEnhancedOverlap(run domain.RunID) {
	if s.cfg.SteerOverlap == nil || !s.enterRun(run) {
		return
	}
	defer s.leaveRun(run)
	if _, _, _, active := s.cfg.Waker.AgentTurn(run); !active {
		return
	}
	ctx, cancel := s.wakeContext(s.serveCtx, run, enhancedWakeTimeout)
	defer cancel()
	state := s.overlapState(ctx, run)
	s.mu.Lock()
	if state == "" {
		delete(s.enhancedOverlaps, run)
	}
	fresh := state != "" && state != s.enhancedOverlaps[run]
	s.mu.Unlock()
	if !fresh {
		return
	}
	err := s.cfg.WakeAdmission(ctx, run, func() error {
		sent, err := s.cfg.SteerOverlap(ctx, run, protocol.CoordOverlapContext(state))
		if sent {
			s.mu.Lock()
			s.enhancedOverlaps[run] = state
			s.mu.Unlock()
		}
		return err
	})
	if err != nil {
		slog.Debug("coord: overlap steer suppressed", "run", run, "error", err)
	}
}

// findings orders shared paths by severity without modifying the radar's
// shared slices. Only the leading group belongs in a proactive warning.
func (s *Service) findings(ctx context.Context, run domain.RunID, peer authorizedPeer) (string, []string, int) {
	if len(peer.files) == 0 {
		return "", nil, 0
	}
	if s.cfg.PeerRisks == nil {
		return "unknown", peer.files, len(peer.files)
	}
	risks := s.cfg.PeerRisks(ctx, run, peer.run)
	if risks == nil {
		return "", nil, 0
	}
	ordered := make([]string, 0, min(len(peer.files), protocol.CoordMaxStatusFiles))
	var strongest string
	var count int
	for _, level := range []string{"conflict", "warning", "unknown", "info"} {
		for _, path := range peer.files {
			if r := risks[path]; r == level || r == "" && level == "unknown" {
				if len(ordered) == cap(ordered) {
					break
				}
				ordered = append(ordered, path)
			}
		}
		if count == 0 && len(ordered) > 0 {
			strongest, count = level, len(ordered)
		}
		if len(ordered) == cap(ordered) {
			break
		}
	}
	return strongest, ordered, count
}

// overlapAlerts is shared by native hooks and server-driven sessions. A
// viewer may receive a warning but never the task or a suggestion to send.
func (s *Service) overlapAlerts(ctx context.Context, run domain.RunID, active []authorizedPeer) ([]protocol.CoordOverlap, bool) {
	if s.cfg.PeerRisks == nil || !slices.ContainsFunc(active, func(p authorizedPeer) bool { return len(p.files) != 0 }) {
		return nil, false
	}
	checks, cancel := context.WithTimeout(ctx, comparisonBudget)
	defer cancel()
	const method = protocol.MethodCoordHookStatus
	self, err := s.resolveRun(ctx, method, run)
	if err != nil || self.Status.Terminal() || self.Permission == domain.PermissionIsolated || s.ownerReaches(ctx, method, self) != nil {
		return nil, false
	}
	reads := s.cfg.CarriedReads.Reads(carry.Viewer{Member: self.MemberID, Run: run})
	var alerts []protocol.CoordOverlap
	pending := false
	for _, peer := range active {
		if len(peer.files) == 0 {
			continue
		}
		risk, paths, n := s.findings(checks, run, peer)
		if risk == "" {
			pending = true
			continue
		}
		if risk != "conflict" && risk != "warning" {
			continue
		}
		target, e := s.resolvePeer(ctx, method, peer.run)
		if e != nil || target.Status.Terminal() || s.reachable(ctx, method, self, target) != nil || reads.Line(ctx, peer.run) != "" {
			continue
		}
		files, _, _ := boundStatusFiles(paths[:min(n, 2)])
		alert := protocol.CoordOverlap{RunID: string(peer.run), Files: files, Risk: risk}
		alert.Contactable = s.authorize(ctx, protocol.MethodCoordSend, self, target) == nil
		if alert.Contactable && s.cfg.CarryMail != nil {
			confined, mailErr := s.cfg.CarryMail.Confined(ctx, run)
			if mailErr != nil {
				continue
			}
			if confined {
				other, peerErr := s.cfg.CarryMail.Confined(ctx, peer.run)
				if peerErr != nil || !other {
					continue
				}
			}
		}
		if alert.Contactable {
			task, hidden := reads.Task(ctx, target.ParentRunID, target.Task)
			if target.Task == "" {
				task, hidden = reads.Title(ctx, target.ID, target.Title)
			}
			if !hidden {
				alert.Task = compactTask(task)
			}
		}
		alerts = append(alerts, alert)
		if len(alerts) == 4 {
			break
		}
	}
	return alerts, pending || ctx.Err() != nil
}

func (s *Service) peerRisks(ctx context.Context, run domain.RunID, status *protocol.CoordStatusResult) {
	if !slices.ContainsFunc(status.Peers, func(p protocol.CoordPeer) bool { return len(p.Files) != 0 }) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, comparisonBudget)
	defer cancel()
	active, err := s.radar.authorizedSet(ctx, run)
	if err != nil {
		return
	}
	for i := range status.Peers {
		p := &status.Peers[i]
		if len(p.Files) == 0 {
			continue
		}
		p.Risk = "unknown"
		for _, peer := range active {
			if string(peer.run) == p.RunID && len(peer.files) > 0 {
				risk, files, _ := s.findings(ctx, run, peer)
				if risk == "" {
					break
				}
				p.Risk = risk
				p.Files, _, _ = boundStatusFiles(files[:min(len(files), len(p.Files))])
				break
			}
		}
	}
}
