package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodAssistantCarrySet, (*Server).assistantCarrySet)
	registerMethod(protocol.MethodAssistantCarryAdopt, (*Server).assistantCarryAdopt)
}

type carriedTrees interface {
	CarriedTreeOf(ctx context.Context, member domain.MemberID, run domain.RunID) (*store.CarriedTree, error)
	SetCarriedTree(ctx context.Context, w store.CarryWrite) (*store.CarriedTree, error)
	AdoptCarriedTrees(ctx context.Context, member domain.MemberID, roots []domain.RunID, device string, at time.Time) ([]store.CarriedTree, error)
	SetUpAt(ctx context.Context, member domain.MemberID) (at time.Time, ok bool, err error)
}

// carryMarks is the store of carried trees while assistant-carry-answers
// is on, and only a person on their own signed-in device reaches it: no
// Assistant, connector or app relaying for them.
func (s *Server) carryMarks(ctx context.Context, method string) (carriedTrees, *protocol.Error) {
	trees, ok := s.cfg.Store.(carriedTrees)
	if !ok || s.cfg.CarryAnswersOn == nil || !s.cfg.CarryAnswersOn(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "carrying is not switched on on this server (assistant-carry-answers)"}
	}
	if !signedInDevice(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method +
			": only you can change what your Assistant carries, from the Cloudfield app or the cloudfield CLI on a signed-in device"}
	}
	return trees, nil
}

// signedInDevice reports whether the call is a person's own, on their
// signed-in device: no Assistant, connector or app relaying for them.
func signedInDevice(ctx context.Context) bool {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	return !fromAssistant(ctx) && id.connector == "" && domain.ViaFrom(ctx) == "" && id.device != ""
}

// carryLocked says why member cannot change the mark of run's tree on
// this call, as carryMarks and assistant.carry.set refuse it: not from a
// signed-in device, or another member controls run or its tree's root.
// It is "" when they can, or when who controls cannot be read.
func (s *Server) carryLocked(ctx context.Context, member domain.MemberID, run *domain.Run) string {
	if !signedInDevice(ctx) {
		return "Change this from the Cloudfield app or the cloudfield CLI on a signed-in device"
	}
	for _, on := range []domain.RunID{run.ID, treeRoot(run)} {
		if name, err := s.controller(ctx, member, on); err == nil && name != "" {
			return name + " controls this session now"
		}
	}
	return ""
}

// controller is the name of the member other than member who controls run,
// "" when none does.
func (s *Server) controller(ctx context.Context, member domain.MemberID, run domain.RunID) (string, error) {
	if s.cfg.Control == nil {
		return "", nil
	}
	lease, held := s.cfg.Control.Status(string(run))
	if !held || lease.MemberID == member {
		return "", nil
	}
	m, err := s.cfg.Store.GetMember(ctx, lease.MemberID)
	if err != nil {
		return "", fmt.Errorf("read who controls session %s: %w", run, err)
	}
	return m.DisplayName, nil
}

func treeRoot(run *domain.Run) domain.RunID {
	if run.ParentRunID != "" && !run.Detached {
		return run.RootRunID
	}
	return run.ID
}

func runCarry(run, root domain.RunID, row *store.CarriedTree) protocol.RunCarry {
	out := protocol.RunCarry{RunID: string(run), RootRunID: string(root)}
	if row != nil {
		out.Mark, out.Version = row.State, row.Version
	}
	return out
}

func (s *Server) assistantCarrySet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	trees, perr := s.carryMarks(ctx, protocol.MethodAssistantCarrySet)
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.CarrySetParams](raw)
	if perr != nil {
		return nil, perr
	}
	run, err := s.reachableRun(ctx, member, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	notOwner := &protocol.Error{Code: protocol.CodeDenied, Message: "only the session's owner carries it"}
	received := &protocol.Error{Code: protocol.CodeDenied, Message: "you received this session; adopt it first"}
	// As the store holds it: a session adopted from another member's home is not theirs to carry.
	ownHome := func(r *domain.Run) bool { return r.HomeMemberID == "" || r.HomeMemberID == member }
	if run.MemberID != member {
		return nil, notOwner
	}
	if run.AdoptionNeeded {
		return nil, received
	}
	if !ownHome(run) {
		return nil, notOwner
	}
	root := treeRoot(run)
	if root != run.ID {
		top, rerr := s.cfg.Store.GetRun(ctx, root)
		if rerr != nil {
			return nil, rpcError(rerr)
		}
		if top.MemberID != member {
			return nil, notOwner
		}
		if top.AdoptionNeeded {
			return nil, received
		}
		if !ownHome(top) {
			return nil, notOwner
		}
	}
	// The named session and its tree's root are written as one row: another
	// member in control of either refuses it.
	for _, id := range []domain.RunID{run.ID, root} {
		name, cerr := s.controller(ctx, member, id)
		if cerr != nil {
			return nil, rpcError(cerr)
		}
		if name != "" {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: name + " controls this session now"}
		}
	}

	// Only assistant.carry.adopt creates a mark; a write at version 0 is the only one that could.
	if p.ExpectedVersion == 0 {
		if _, err = trees.CarriedTreeOf(ctx, member, run.ID); err == nil {
			return nil, carryConflict(ctx, trees, member, run.ID, root)
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, rpcError(err)
		}
		if _, setUp, serr := trees.SetUpAt(ctx, member); serr != nil {
			return nil, rpcError(serr)
		} else if !setUp {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: protocol.MethodAssistantCarrySet + ": set up your Assistant first"}
		}
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: protocol.MethodAssistantCarrySet +
			": your Assistant does not carry this session; Carry this one carries a session you started before setup"}
	}
	row, err := trees.SetCarriedTree(ctx, store.CarryWrite{Member: member, Run: run.ID, To: p.State, Source: store.CarrySourcePerson,
		Device: string(connDevice(ctx)), Version: p.ExpectedVersion, At: time.Now()})
	switch {
	case errors.Is(err, store.ErrCarryNotOwn):
		return nil, notOwner
	case errors.Is(err, store.ErrConflict):
		return nil, carryConflict(ctx, trees, member, run.ID, root)
	case errors.Is(err, store.ErrCarryTransition):
		from := ""
		if row != nil {
			from = row.State
		}
		return nil, invalidParams(store.CarryStateWords(from) + " cannot change to " + store.CarryStateWords(p.State))
	case err != nil:
		return nil, rpcError(err)
	}
	// The mark is written: pushes it leaves held go at their next recheck.
	if row.State != store.CarriedCarried && s.cfg.ReleaseHeldTree != nil {
		if err = s.cfg.ReleaseHeldTree(ctx, member, root); err != nil {
			slog.Warn("sshd: release the pushes held in a session tree no longer carried", "root", root, "error", err)
		}
	}
	return runCarry(run.ID, root, row), nil
}

// carryConflict is the conflict of a stale write to run's tree, carrying
// the tree's mark as it is now.
func carryConflict(ctx context.Context, trees carriedTrees, member domain.MemberID, run, root domain.RunID) *protocol.Error {
	current, err := trees.CarriedTreeOf(ctx, member, run)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return rpcError(err)
	}
	data, err := json.Marshal(runCarry(run, root, current))
	if err != nil {
		return rpcError(err)
	}
	now := ""
	if current != nil {
		now = current.State
	}
	return &protocol.Error{Code: protocol.CodeConflict, Message: "changed on another device: it is now " + store.CarryStateWords(now), Data: data}
}

func (s *Server) assistantCarryAdopt(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	method := protocol.MethodAssistantCarryAdopt
	trees, perr := s.carryMarks(ctx, method)
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.CarryAdoptParams](raw)
	if perr != nil {
		return nil, perr
	}
	if _, setUp, err := trees.SetUpAt(ctx, member); err != nil {
		return nil, rpcError(err)
	} else if !setUp {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": set up your Assistant first"}
	}
	if len(p.RunIDs) > protocol.CarryAdoptMax {
		return nil, invalidParams(fmt.Sprintf("%s: at most %d sessions at once", method, protocol.CarryAdoptMax))
	}
	roots := make([]domain.RunID, 0, len(p.RunIDs))
	for _, id := range p.RunIDs {
		root := domain.RunID(id)
		_, err := s.reachableRun(ctx, member, root)
		name := ""
		if err == nil {
			name, err = s.controller(ctx, member, root)
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, permissions.ErrNoAccess) {
			return nil, rpcError(err)
		}
		if err != nil || name != "" {
			return nil, invalidParams(method + ": " + (&store.CarryAdoptError{Run: root}).Error())
		}
		roots = append(roots, root)
	}
	rows, err := trees.AdoptCarriedTrees(ctx, member, roots, string(connDevice(ctx)), time.Now())
	if named := (*store.CarryAdoptError)(nil); errors.As(err, &named) {
		return nil, invalidParams(method + ": " + named.Error())
	}
	if continues := (*store.CarryContinuesError)(nil); errors.As(err, &continues) {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": " + continues.Error()}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	out := make([]protocol.RunCarry, 0, len(rows))
	for i := range rows {
		out = append(out, runCarry(rows[i].RootRunID, rows[i].RootRunID, &rows[i]))
	}
	return out, nil
}
