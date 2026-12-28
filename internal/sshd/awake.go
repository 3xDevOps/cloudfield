package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

func init() {
	registerMethod(protocol.MethodServerAwakeSettings, (*Server).serverAwakeSettings)
	registerMethod(protocol.MethodServerAwake, (*Server).serverAwake)
}

// awakeSettingsOn refuses method on a server started without the
// awake-settings option.
func (s *Server) awakeSettingsOn(method string) *protocol.Error {
	if s.cfg.AwakeSettings {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": this server runs without the awake-settings option; turn it on with: sudo cloudfield-server config set awake-settings true, then restart the server"}
}

func wireAwakeSettings(s domain.AwakeSettings) protocol.AwakeSettings {
	return protocol.AwakeSettings{
		MaxAwakeSessions: s.MaxAwakeSessions, MaxWaitingStarts: s.MaxWaitingStarts, StartWaitSeconds: int64(s.StartWait / time.Second),
		CPUFloor: s.CPUFloor, HostCPUReserve: s.HostCPUReserve, SessionSliceWeight: s.SessionSliceWeight, MaxSpares: s.MaxSpares, StartBrakes: s.StartBrakes,
	}
}

func (s *Server) serverAwakeSettings(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodServerAwakeSettings
	if perr := s.awakeSettingsOn(method); perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.ServerAwakeSettingsParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr := s.requireSuperAdmin(ctx, member, method); perr != nil {
		return nil, perr
	}
	cores, physical := scheduler.HostCores()
	managed := s.cfg.Operator.Current().Managed
	if w := p.Settings; w != nil {
		if managed {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": set by your operator"}
		}
		cpus := func(v float64) bool { return !math.IsNaN(v) && v >= 0 && v <= float64(cores) }
		switch {
		case w.MaxAwakeSessions < 0 || w.MaxWaitingStarts < 0 || w.StartWaitSeconds < 0 || w.MaxSpares < 0:
			return nil, invalidParams(method + ": max_awake_sessions, max_waiting_starts, start_wait_seconds and max_spares must be 0 or more")
		case w.StartWaitSeconds > int64(domain.MaxStartWait/time.Second):
			return nil, invalidParams(fmt.Sprintf("%s: start_wait_seconds must be at most %d, not %d", method, int64(domain.MaxStartWait/time.Second), w.StartWaitSeconds))
		case !cpus(w.CPUFloor) || !cpus(w.HostCPUReserve):
			return nil, invalidParams(fmt.Sprintf("%s: cpu_floor and host_cpu_reserve must be between 0 and the server's %d cores", method, cores))
		case w.SessionSliceWeight != 0 && (w.SessionSliceWeight < 1 || w.SessionSliceWeight > 10000):
			return nil, invalidParams(fmt.Sprintf("%s: session_slice_weight must be 0 (not set) or 1 to 10000, not %d", method, w.SessionSliceWeight))
		}
		err := s.cfg.Store.SetAwakeSettings(ctx, member, domain.AwakeSettings{
			MaxAwakeSessions: w.MaxAwakeSessions, MaxWaitingStarts: w.MaxWaitingStarts, StartWait: time.Duration(w.StartWaitSeconds) * time.Second,
			CPUFloor: w.CPUFloor, HostCPUReserve: w.HostCPUReserve, SessionSliceWeight: w.SessionSliceWeight, MaxSpares: w.MaxSpares, StartBrakes: w.StartBrakes,
		})
		if err != nil {
			return nil, rpcError(err)
		}
		if err = s.cfg.Runs.ApplyAwakeSettings(ctx); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("%s: the settings are saved, and not all are in force: %v", method, err)}
		}
		// A higher limit is room for a start that waits.
		s.RoomAppeared()
	}
	settings, err := s.cfg.Store.AwakeSettings(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	operator := s.cfg.Operator.Status()
	effective, defaults := scheduler.EffectiveAwake(settings, operator), scheduler.EffectiveAwake(domain.AwakeSettings{}, operator)
	builders, err := s.cfg.Store.CountBuilders(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var limits protocol.StartLimits
	limits.Minute, limits.Hour, limits.Day = scheduler.StartLimits(effective.MaxAwakeSessions, builders)
	effective.MaxWaitingStarts, effective.StartWait, effective.MaxSpares = effective.WaitingStarts(), effective.Wait(), effective.Spares()
	defaults.MaxWaitingStarts, defaults.StartWait, defaults.MaxSpares = defaults.WaitingStarts(), defaults.Wait(), defaults.Spares()
	return protocol.ServerAwakeSettings{
		Settings: wireAwakeSettings(settings), Effective: wireAwakeSettings(effective), Defaults: wireAwakeSettings(defaults),
		Awake: len(s.cfg.Runs.AwakeSessions()), Cores: cores, CoresAreThreads: !physical, Managed: managed, StartLimits: limits,
	}, nil
}

// serverAwake names the awake sessions to a member whose start waits for
// one: those the member may read, and the rest as a count by owner.
func (s *Server) serverAwake(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	if perr := s.awakeSettingsOn(protocol.MethodServerAwake); perr != nil {
		return nil, perr
	}
	settings, err := s.cfg.Store.AwakeSettings(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	settings = scheduler.EffectiveAwake(settings, s.cfg.Operator.Status())
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	awake := s.cfg.Runs.AwakeSessions()
	out := protocol.ServerAwake{Awake: len(awake), Limit: settings.MaxAwakeSessions, Holding: []protocol.AwakeHolder{}, Others: []protocol.AwakeOthers{}}
	names := map[domain.MemberID]string{}
	owner := func(id domain.MemberID) string {
		if _, ok := names[id]; !ok {
			names[id] = string(id)
			if m, getErr := s.cfg.Store.GetMember(ctx, id); getErr == nil {
				names[id] = cmp.Or(m.DisplayName, string(id))
			}
		}
		return names[id]
	}
	others := map[string]int{}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	for _, h := range awake {
		// A start admitted a moment ago has no row yet, and is its member's.
		r, runErr := s.cfg.Store.GetRun(ctx, h.Run)
		if runErr != nil {
			others[owner(h.Member)]++
			continue
		}
		ws, wsErr := s.cfg.Store.GetWorkspace(ctx, r.WorkspaceID)
		if wsErr != nil || permissions.Check(permissions.View, actor, runTargetOf(r, ws)) != nil {
			others[owner(r.MemberID)]++
			continue
		}
		read := *r
		reads.DomainRun(ctx, &read)
		out.Holding = append(out.Holding, protocol.AwakeHolder{
			RunID: string(r.ID), Title: cmp.Or(read.Title, read.Task), Owner: owner(r.MemberID), Working: h.Working,
			MayPause: permissions.Check(permissions.Steer, actor, runTargetOf(r, ws)) == nil,
		})
	}
	for name, count := range others {
		out.Others = append(out.Others, protocol.AwakeOthers{Owner: name, Count: count})
	}
	slices.SortFunc(out.Others, func(a, b protocol.AwakeOthers) int { return cmp.Compare(a.Owner, b.Owner) })
	return out, nil
}
