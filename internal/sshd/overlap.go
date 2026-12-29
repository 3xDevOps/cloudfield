package sshd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodRunOverlaps, (*Server).runOverlaps)
}

func (s *Server) runOverlaps(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunOverlapsParams](params)
	if perr != nil {
		return nil, perr
	}
	pair := p.RunID != "" && p.PeerRunID != ""
	if !pair && (p.RunID != "" || p.PeerRunID != "") {
		return nil, invalidParams("run_id and peer_run_id name one pair: give both or neither")
	}
	idx := s.cfg.Services.Overlaps
	if idx == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.overlaps: conflict radar is not enabled"}
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	reached := map[domain.RunID]bool{}
	reaches := func(id domain.RunID) (bool, error) {
		if ok, seen := reached[id]; seen {
			return ok, nil
		}
		run, gerr := s.cfg.Store.GetRun(ctx, id)
		switch {
		case errors.Is(gerr, store.ErrNotFound):
			reached[id] = false
		case gerr != nil:
			return false, gerr
		default:
			reached[id] = reachesRun(actor, run)
		}
		return reached[id], nil
	}
	// A session whose checkout the caller does not read is refused when
	// the pair names it, and otherwise left out as one it does not reach.
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	shown := func(id domain.RunID) (bool, error) {
		ok, rerr := reaches(id)
		return ok && reads.Line(ctx, id) == "", rerr
	}
	if pair {
		for _, id := range []domain.RunID{domain.RunID(p.RunID), domain.RunID(p.PeerRunID)} {
			ok, rerr := reaches(id)
			if rerr != nil {
				return nil, rpcError(rerr)
			}
			if line := reads.Line(ctx, id); ok && line != "" {
				return nil, &protocol.Error{Code: protocol.CodeDenied, Message: line}
			}
		}
	}
	entries, err := idx.Overlaps(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	out := make([]protocol.Overlap, 0, len(entries))
	for _, e := range entries {
		if pair && string(e.RunID) != p.RunID {
			continue
		}
		ok, err := shown(e.RunID)
		if err != nil {
			return nil, rpcError(err)
		}
		if !ok {
			continue
		}
		peers := make([]protocol.OverlapPeer, 0, len(e.With))
		shared := make(map[string]struct{})
		for _, peer := range e.With {
			if pair && string(peer.RunID) != p.PeerRunID {
				continue
			}
			ok, err := shown(peer.RunID)
			if err != nil {
				return nil, rpcError(err)
			}
			if !ok {
				continue
			}
			for _, f := range peer.Files {
				shared[f] = struct{}{}
			}
			files := peer.Files
			if !pair {
				files = files[:min(len(files), events.OverlapSampleFiles)]
			}
			peers = append(peers, protocol.OverlapPeer{
				RunID:     string(peer.RunID),
				MemberID:  string(peer.MemberID),
				Files:     files,
				FileCount: len(peer.Files),
			})
		}
		if len(peers) == 0 {
			continue
		}
		out = append(out, protocol.Overlap{RunID: string(e.RunID), FileCount: len(shared), With: peers})
	}
	return protocol.RunOverlapsResult{Overlaps: out}, nil
}
