package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/resourcemap"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// resourceMapInterval is how often the scheduler reads a VM's CPU.
const resourceMapInterval = 10 * time.Second

func init() {
	registerMethod(protocol.MethodSystemResourceMap, (*Server).systemResourceMap)
}

// ResourceMapReader reports each session VM's host readings.
type ResourceMapReader interface {
	ResourceMap(ctx context.Context) []resourcemap.VM
}

// systemResourceMap decides what the caller may see of each session before
// it builds that session's entry: one they do not reach gives its amounts
// and, where the caller sees that member, its owner, and nothing else.
func (s *Server) systemResourceMap(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	reader := s.cfg.Services.ResourceMap
	if reader == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "system.resource_map: the server was not started with -resource-map"}
	}
	vms := reader.ResourceMap(ctx)
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	sees, err := s.visibleMembers(ctx, actor)
	if err != nil {
		return nil, rpcError(err)
	}
	admin := permissions.Check(permissions.ServerAdmin, actor, permissions.Target{}) == nil
	l := s.cfg.Operator.Lookup(operator.Limits{})
	limits := resourcemap.Limits{CPUCores: float64(l.VCPUs), MemoryBytes: float64(l.MemoryBytes), DiskBytes: float64(l.DiskBytes)}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	now := time.Now()
	m := resourcemap.Build(vms, limits, now)
	result := protocol.ResourceMapResult{
		AtMS: now.UnixMilli(), IntervalMS: resourceMapInterval.Milliseconds(),
		CPU: mapTotal(m.CPU), Memory: mapTotal(m.Memory), Disk: mapTotal(m.Disk),
		Sessions: []protocol.ResourceMapSession{},
	}
	var other []resourcemap.Block
	for _, b := range m.Blocks {
		if b.Spare {
			if admin {
				result.Sessions = append(result.Sessions, mapSized("spare", b))
			} else {
				other = append(other, b)
			}
			continue
		}
		run, err := s.cfg.Store.GetRun(ctx, b.Run)
		if errors.Is(err, store.ErrNotFound) {
			other = append(other, b)
			continue
		}
		if err != nil {
			return nil, rpcError(err)
		}
		if !reachesRun(actor, run) {
			hidden := mapSized("hidden", b)
			if sees(run.MemberID) {
				hidden.OwnerID = string(run.MemberID)
			}
			result.Sessions = append(result.Sessions, hidden)
			continue
		}
		session := mapSized("session", b)
		session.RunID, session.WorkspaceID, session.OwnerID = string(run.ID), string(run.WorkspaceID), string(run.MemberID)
		session.Title, _ = reads.Title(ctx, run.ID, run.Title)
		session.State, session.Held, session.Frozen = string(b.State), b.Held, b.Frozen
		for _, p := range b.Parts {
			part := protocol.ResourceMapPart{Kind: string(p.Kind), CPU: mapAmount(p.CPU), Memory: mapAmount(p.Memory), Disk: mapAmount(p.Disk)}
			if p.Kind == resourcemap.HelperPart {
				helper, err := s.cfg.Store.GetRun(ctx, p.Run)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return nil, rpcError(err)
				}
				if err == nil && reachesRun(actor, helper) {
					part.RunID = string(helper.ID)
					part.Title, _ = reads.Title(ctx, helper.ID, resourceMapTitle(actor, run, helper))
				}
			}
			session.Parts = append(session.Parts, part)
		}
		result.Sessions = append(result.Sessions, session)
	}
	if len(other) > 0 {
		var cpu, memory, disk []resourcemap.Amount
		for _, b := range other {
			cpu, memory, disk = append(cpu, b.CPU), append(memory, b.Memory), append(disk, b.Disk)
		}
		result.Sessions = append(result.Sessions, protocol.ResourceMapSession{
			Kind: "other", CPU: mapAmount(resourcemap.Sum(cpu...)), Memory: mapAmount(resourcemap.Sum(memory...)), Disk: mapAmount(resourcemap.Sum(disk...)),
		})
	}
	// The scheduler lists sessions in no order. This one places a hidden
	// session by its amounts alone.
	slices.SortStableFunc(result.Sessions, func(a, b protocol.ResourceMapSession) int {
		return cmp.Or(
			cmp.Compare(mapValue(b.Memory), mapValue(a.Memory)),
			cmp.Compare(mapValue(b.CPU), mapValue(a.CPU)),
			cmp.Compare(mapValue(b.Disk), mapValue(a.Disk)),
			cmp.Compare(a.RunID, b.RunID),
		)
	})
	return result, nil
}

// mapSized is b's entry with its kind and amounts and nothing that names
// the session.
func mapSized(kind string, b resourcemap.Block) protocol.ResourceMapSession {
	return protocol.ResourceMapSession{Kind: kind, CPU: mapAmount(b.CPU), Memory: mapAmount(b.Memory), Disk: mapAmount(b.Disk)}
}

func mapAmount(a resourcemap.Amount) protocol.ResourceMapAmount {
	if !a.OK() {
		return protocol.ResourceMapAmount{Unavailable: cmp.Or(a.Why, resourcemap.NotMeasured)}
	}
	return protocol.ResourceMapAmount{Value: &a.Value}
}

func mapValue(a protocol.ResourceMapAmount) float64 {
	if a.Value == nil {
		return -1
	}
	return *a.Value
}

func mapTotal(t resourcemap.Total) protocol.ResourceMapTotal {
	out := protocol.ResourceMapTotal{Used: t.Used, Unavailable: t.Missing}
	if t.Limit > 0 {
		out.Limit = &t.Limit
	}
	if t.Free.OK() {
		out.Free = &t.Free.Value
	}
	return out
}

func resourceMapTitle(actor permissions.Actor, vm, group *domain.Run) string {
	if vm == nil || group == nil || !reachesRun(actor, vm) || !reachesRun(actor, group) {
		return ""
	}
	return group.Title
}
