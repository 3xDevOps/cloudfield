package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodWorkspaceSettings, permissions.WorkspaceAdmin, workspaceTarget, (*Server).workspaceSettings)
	registerGuarded(protocol.MethodWorkspaceOrigin, permissions.Push, workspaceTarget, (*Server).workspaceOrigin)
	registerGuarded(protocol.MethodRunProtect, permissions.Protect, runTarget, (*Server).runProtect)
}

// workspaceSettings updates a workspace's settings (admin only; the guard
// has already checked WorkspaceAdmin). The change is stamped into the
// workspace timeline attributed to the caller.
func (s *Server) workspaceSettings(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.WorkspaceSettingsParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" {
		return nil, invalidParams("workspace_id is required")
	}
	policy := ""
	if p.SteerOthers != nil {
		policy = *p.SteerOthers
	}
	if !domain.ValidSteerOthers(policy) {
		return nil, invalidParams(`steer_others must be "" or "admins_only"`)
	}
	// Decoded by the same field match as p, any key case and the last of
	// duplicates, so a null here is the null p read as no prefix.
	var raw struct {
		BranchPrefix json.RawMessage `json:"branch_prefix"`
	}
	_ = json.Unmarshal(params, &raw)
	if string(raw.BranchPrefix) == "null" {
		return nil, invalidParams(`branch_prefix must be a string; "" names branches at the top level`)
	}
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(params, &keys)
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	id := domain.WorkspaceID(p.WorkspaceID)
	if cerr := permissions.Check(permissions.WorkspaceAdmin, actor, permissions.Target{Workspace: id}); cerr != nil {
		return nil, checkError(protocol.MethodWorkspaceSettings, cerr)
	}
	if perr := s.dailySettings(ctx, member, params); perr != nil {
		return nil, perr
	}
	if p.BranchPrefix != nil {
		if err = s.cfg.Git.CheckBranchPrefix(ctx, id, *p.BranchPrefix); errors.Is(err, gitengine.ErrBranchPrefix) {
			return nil, invalidParams(strings.TrimPrefix(err.Error(), "gitengine: "))
		} else if err != nil {
			return nil, rpcError(err)
		}
	}
	others := p.Questions != nil || p.Knowledge != nil || p.BranchPrefix != nil
	if _, steer := keys["steer_others"]; !steer && others {
		return s.workspaceSwitches(ctx, member, id, p)
	}

	var workspaceRuns []*domain.Run
	if s.cfg.Control != nil {
		var listErr error
		workspaceRuns, listErr = s.cfg.Store.ListRunsByWorkspace(ctx, id)
		if listErr != nil {
			return nil, rpcError(listErr)
		}
	}
	update := func() error { return s.cfg.Store.SetWorkspaceSteerOthers(ctx, id, policy) }
	apply := func() error {
		if s.cfg.Control == nil {
			return update()
		}
		updated := false
		for _, run := range workspaceRuns {
			if run.Status.Terminal() {
				continue
			}
			if _, updateErr := s.cfg.Control.AdmitRevoke(string(run.ID), control.RevocationPermission, func() error {
				if updated {
					return nil
				}
				if applyErr := update(); applyErr != nil {
					return applyErr
				}
				updated = true
				return nil
			}); updateErr != nil {
				return updateErr
			}
		}
		if !updated {
			return update()
		}
		return nil
	}
	updateErr := apply()
	sweepCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanUpLimit)
	defer cancel()
	// A write that reports an error may still be saved. The sweep ends only
	// choices whose member lacks the right now, so it runs either way.
	sweepErr := s.endLostAutoAllow(sweepCtx, protocol.MethodWorkspaceSettings)
	if updateErr != nil {
		return nil, rpcError(errors.Join(updateErr, sweepErr))
	}
	if sweepErr != nil {
		return nil, rpcError(fmt.Errorf("%s: steer_others is changed, but %w", protocol.MethodWorkspaceSettings, sweepErr))
	}
	if others {
		if _, perr := s.workspaceSwitches(ctx, member, id, p); perr != nil {
			return nil, perr
		}
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	setting := policy
	if setting == "" {
		setting = "default"
	}
	_, _ = s.cfg.Bus.Publish(ctx, events.Event{
		WorkspaceID: ws.ID,
		ActorID:     member,
		Payload: events.TimelinePayload{
			Kind:    events.TimelineNote,
			Message: "workspace settings: steer_others set to " + setting,
		},
	})
	return protocol.WorkspaceSettingsResult{Workspace: protocol.WorkspaceFromDomain(ws)}, nil
}

// workspaceSwitches turns each of a workspace's questions and knowledge
// switches that p sets on or off, sets its branch prefix when p does, and
// notes each in the workspace timeline.
func (s *Server) workspaceSwitches(ctx context.Context, member domain.MemberID, id domain.WorkspaceID, p protocol.WorkspaceSettingsParams) (any, *protocol.Error) {
	for _, sw := range []struct {
		name string
		on   *bool
		set  func(context.Context, domain.WorkspaceID, bool) error
	}{
		{"questions", p.Questions, func(ctx context.Context, id domain.WorkspaceID, on bool) error {
			return s.cfg.Store.SetWorkspaceQuestions(ctx, id, on, member)
		}},
		{"knowledge", p.Knowledge, s.cfg.Store.SetWorkspaceKnowledge},
	} {
		if sw.on == nil {
			continue
		}
		if err := sw.set(ctx, id, *sw.on); err != nil {
			return nil, rpcError(err)
		}
		if sw.name == "knowledge" && !*sw.on {
			s.cfg.Runs.ClearWithdrawnPacks(ctx, id)
		}
		state := "off"
		if *sw.on {
			state = "on"
		}
		_, _ = s.cfg.Bus.Publish(ctx, events.Event{
			WorkspaceID: id,
			ActorID:     member,
			Payload:     events.TimelinePayload{Kind: events.TimelineNote, Message: "workspace settings: " + sw.name + " set to " + state},
		})
	}
	if p.BranchPrefix != nil {
		if err := s.cfg.Store.SetWorkspaceBranchPrefix(ctx, id, *p.BranchPrefix); err != nil {
			return nil, rpcError(err)
		}
		_, _ = s.cfg.Bus.Publish(ctx, events.Event{
			WorkspaceID: id,
			ActorID:     member,
			Payload:     events.TimelinePayload{Kind: events.TimelineNote, Message: fmt.Sprintf("workspace settings: branch_prefix set to %q", *p.BranchPrefix)},
		})
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.WorkspaceSettingsResult{Workspace: protocol.WorkspaceFromDomain(ws)}, nil
}

// workspaceOrigin sets the upstream git URL the workspace's run checkouts
// push to (collaborator or admin; the guard has already checked Push
// against the workspace). This is the one place an origin is normalized,
// so every caller records the same URL. The change is stamped into the
// workspace timeline attributed to the caller.
func (s *Server) workspaceOrigin(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.WorkspaceOriginParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" {
		return nil, invalidParams("workspace_id is required")
	}
	// The raw input is what gets validated: normalization would turn an
	// option-shaped scp form into an innocent https URL, and the caller
	// should hear that the input was refused.
	if !domain.ValidOrigin(p.Origin) {
		return nil, invalidParams("origin must be empty or a git URL (https://, http://, ssh://, git://, an absolute path, or user@host:path)")
	}
	origin := domain.NormalizeOrigin(p.Origin)
	id := domain.WorkspaceID(p.WorkspaceID)
	if err := s.cfg.Store.SetWorkspaceOrigin(ctx, id, origin); err != nil {
		return nil, rpcError(err)
	}
	s.setIcon(ctx, id)
	ws, err := s.cfg.Store.GetWorkspace(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	note := "workspace origin cleared"
	if ws.Origin != "" {
		// Every reader of the workspace, and every agent that reads its timeline, sees this note.
		note = "workspace origin set"
		if shown := domain.OriginForNote(ws.Origin); shown != "" {
			note += " to " + shown
		}
	}
	_, _ = s.cfg.Bus.Publish(ctx, events.Event{
		WorkspaceID: ws.ID,
		ActorID:     member,
		Payload: events.TimelinePayload{
			Kind:    events.TimelineNote,
			Message: note,
		},
	})
	return protocol.WorkspaceOriginResult{Workspace: protocol.WorkspaceFromDomain(ws)}, nil
}

// runProtect toggles a run's protected flag (owner or admin; the guard has
// already checked Protect against the run). The change is stamped into the
// workspace timeline attributed to the caller.
func (s *Server) runProtect(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunProtectParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	id := domain.RunID(p.RunID)
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, id)
	if err != nil {
		return nil, rpcError(err)
	}
	if cerr := permissions.Check(permissions.Protect, actor, target); cerr != nil {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunProtect + ": " + cerr.Error()}
	}

	if p.Protected {
		if rooms := s.cfg.Services.Rooms; rooms != nil {
			// Protect can fail after protecting, on a publication.
			if protectErr := rooms.Protect(ctx, id, member); protectErr != nil {
				endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanUpLimit)
				defer cancel()
				_, endErr := scheduler.AutoAllowNow(endCtx, s.cfg.Store, s.cfg.Bus, id)
				return nil, collaborationRPCError(errors.Join(protectErr, endErr))
			}
		} else {
			update := func() error {
				if atomicStore, ok := s.cfg.Store.(store.RunProtectionStore); ok {
					_, storeErr := atomicStore.SetRunProtectedAndCancelQueuedSteerRequests(ctx, id, true, member, time.Now().UTC())
					return storeErr
				}
				return s.cfg.Store.SetRunProtected(ctx, id, true)
			}
			if s.cfg.Control != nil {
				if _, protectErr := s.cfg.Control.AdmitRevoke(string(id), control.RevocationPermission, update); protectErr != nil {
					return nil, rpcError(protectErr)
				}
			} else if updateErr := update(); updateErr != nil {
				return nil, rpcError(updateErr)
			}
		}
	} else {
		update := func() error {
			if atomicStore, ok := s.cfg.Store.(store.RunProtectionStore); ok {
				_, storeErr := atomicStore.SetRunProtectedAndCancelQueuedSteerRequests(ctx, id, false, member, time.Now().UTC())
				return storeErr
			}
			return s.cfg.Store.SetRunProtected(ctx, id, false)
		}
		if s.cfg.Control != nil {
			if _, updateErr := s.cfg.Control.AdmitRevoke(string(id), control.RevocationRevoked, update); updateErr != nil {
				return nil, rpcError(updateErr)
			}
		} else if updateErr := update(); updateErr != nil {
			return nil, rpcError(updateErr)
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanUpLimit)
	defer cancel()
	// Protection takes the right to steer this session alone: every other
	// session is judged by its own flag.
	if _, endErr := scheduler.AutoAllowNow(ctx, s.cfg.Store, s.cfg.Bus, id); endErr != nil {
		return nil, rpcError(fmt.Errorf("%s: session %s's protection is changed, but %w", protocol.MethodRunProtect, id, endErr))
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	var publicationErrs []error
	if s.cfg.Bus != nil {
		if _, publishErr := s.cfg.Bus.Publish(ctx, events.Event{
			WorkspaceID: run.WorkspaceID,
			RunID:       run.ID,
			ActorID:     member,
			Payload:     events.RunProtectedPayload{Protected: p.Protected},
		}); publishErr != nil {
			publicationErrs = append(publicationErrs, fmt.Errorf("publish session protection refresh event: %w", publishErr))
		}
		msg := "session protection disabled"
		if run.Protected {
			msg = "session protection enabled"
		}
		if _, publishErr := s.cfg.Bus.Publish(ctx, events.Event{
			WorkspaceID: run.WorkspaceID,
			RunID:       run.ID,
			ActorID:     member,
			Payload:     events.TimelinePayload{Kind: events.TimelineNote, Message: msg},
		}); publishErr != nil {
			publicationErrs = append(publicationErrs, fmt.Errorf("publish session protection timeline event: %w", publishErr))
		}
	}
	if len(publicationErrs) != 0 {
		return nil, rpcError(errors.Join(publicationErrs...))
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, run)}, nil
}
