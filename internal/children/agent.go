package children

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// MaxTaskBytes bounds a child's task text so the whole request, escaped,
// fits the run socket's 64 KiB request limit.
const MaxTaskBytes = 24 << 10

const startNext = "The subsession's report arrives in your inbox and wakes you: end your turn or report waiting --for agents. Do not poll it."

// Capabilities are the child methods run may call now.
func (s *Service) Capabilities(ctx context.Context, run domain.RunID) ([]string, error) {
	p, err := s.resolve(ctx, run)
	if err != nil {
		return nil, err
	}
	caps := []string{protocol.MethodChildOptions, protocol.MethodChildList, protocol.MethodChildCancel, protocol.MethodChildFetch, protocol.MethodChildDiscard}
	if p.refusal == "" {
		caps = append(caps, protocol.MethodChildStart)
	}
	return caps, nil
}

func (s *Service) HandleAgent(ctx context.Context, run domain.RunID, method string, raw json.RawMessage) (any, error) {
	switch method {
	case protocol.MethodChildOptions:
		p, perr := decode[protocol.ChildOptionsParams](raw)
		if perr != nil {
			return nil, perr
		}
		return s.options(ctx, run, p)
	case protocol.MethodChildStart:
		p, perr := decode[protocol.ChildStartParams](raw)
		if perr != nil {
			return nil, perr
		}
		// Only a person chooses whether permission requests are answered
		// without one; a subsession follows its parent.
		var person struct {
			PermissionPrompts json.RawMessage `json:"permission_prompts"`
		}
		if json.Unmarshal(raw, &person) == nil && person.PermissionPrompts != nil {
			return nil, invalid("%s: permission_prompts is a person's choice at launch; a subsession follows its parent session", method)
		}
		return s.start(ctx, run, p)
	case protocol.MethodChildList:
		p, perr := decode[protocol.ChildListParams](raw)
		if perr != nil {
			return nil, perr
		}
		return s.list(ctx, run, p)
	case protocol.MethodChildCancel, protocol.MethodChildFetch, protocol.MethodChildDiscard:
		p, perr := decode[protocol.ChildRunParams](raw)
		if perr != nil {
			return nil, perr
		}
		c, perr := s.ownChild(ctx, run, p.RunID, method)
		if perr != nil {
			return nil, perr
		}
		if c.Detached {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: subsession %s is detached from session %s and runs on its own", method, c.RunID, run)}
		}
		switch method {
		case protocol.MethodChildCancel:
			return s.cancelChild(ctx, c)
		case protocol.MethodChildDiscard:
			return s.discard(ctx, c)
		}
		return s.fetch(ctx, c)
	}
	return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
}

func decode[T any](raw json.RawMessage) (T, *protocol.Error) {
	var p T
	if len(raw) == 0 {
		return p, nil
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, invalid("invalid params: %s", err.Error())
	}
	return p, nil
}

func (s *Service) options(ctx context.Context, run domain.RunID, req protocol.ChildOptionsParams) (protocol.ChildOptionsResult, error) {
	p, err := s.resolve(ctx, run)
	if err != nil {
		return protocol.ChildOptionsResult{}, rpcErr(protocol.MethodChildOptions, err)
	}
	counts, err := s.cfg.Store.ChildCounts(ctx, p.parent.ID)
	if err != nil {
		return protocol.ChildOptionsResult{}, rpcErr(protocol.MethodChildOptions, err)
	}
	out := protocol.ChildOptionsResult{
		Allowed: p.refusal == "", Reason: p.refusal, OwnerID: string(p.owner),
		Limits: limitsWire(p.limits), Busy: counts.Busy, Queued: counts.Queued,
		Choices: []protocol.ChildChoice{},
	}
	if p.refusal != "" {
		return out, nil
	}
	if out.Choices, err = s.choices(ctx, p); err != nil {
		return protocol.ChildOptionsResult{}, rpcErr(protocol.MethodChildOptions, err)
	}
	if req.Harness != "" {
		for i, c := range out.Choices {
			if c.Harness != req.Harness || c.Model != "" || (c.Status != choiceReady && c.Status != choiceExhausted) {
				continue
			}
			models, err := s.cfg.Runs.AgentModels(ctx, p.owner, domain.MemberID(c.AccountMemberID), c.Harness, false)
			if err != nil {
				return protocol.ChildOptionsResult{}, rpcErr(protocol.MethodChildOptions, err)
			}
			for _, m := range models.Models {
				out.Choices[i].Models = append(out.Choices[i].Models, m.ID)
			}
			out.Choices[i].ModelsError = models.Error
		}
	}
	return out, nil
}

func (s *Service) start(ctx context.Context, run domain.RunID, req protocol.ChildStartParams) (protocol.ChildReceipt, error) {
	const method = protocol.MethodChildStart
	req.Purpose = trimPurpose(req.Purpose)
	switch {
	case req.Harness == "":
		return protocol.ChildReceipt{}, invalid("harness is required")
	case req.Purpose == "":
		return protocol.ChildReceipt{}, invalid("purpose is required: 3-8 words the dashboard shows")
	case strings.TrimSpace(req.Task) == "":
		return protocol.ChildReceipt{}, invalid("task is required: the subsession sees only this text")
	case len(req.Task) > MaxTaskBytes:
		return protocol.ChildReceipt{}, invalid("task exceeds %d bytes", MaxTaskBytes)
	case req.IdempotencyKey == "" || len(req.IdempotencyKey) > protocol.CoordMaxIdempotencyKeyBytes || strings.ContainsAny(req.IdempotencyKey, "\x00\r\n"):
		return protocol.ChildReceipt{}, invalid("idempotency_key is required and must be one line of at most %d bytes", protocol.CoordMaxIdempotencyKeyBytes)
	}
	if prior, err := s.priorStart(ctx, run, req); prior != nil || err != nil {
		return s.receipt(ctx, prior, err)
	}
	p, err := s.resolve(ctx, run)
	if err != nil {
		return protocol.ChildReceipt{}, rpcErr(method, err)
	}
	if p.refusal != "" {
		return protocol.ChildReceipt{}, denied("%s: %s", method, p.refusal)
	}
	spec, perr := s.choose(ctx, p, req)
	if perr != nil {
		return protocol.ChildReceipt{}, perr
	}
	// The subsession starts from the parent's branch by name, so the name
	// is made final first and read after.
	if err = s.cfg.Runs.FinalizeBranch(ctx, p.parent.ID); err != nil {
		return protocol.ChildReceipt{}, rpcErr(method, fmt.Errorf("keep the parent's branch name: %w", err))
	}
	base, err := s.cfg.Git.PublishRunBranch(ctx, p.parent.ID)
	if err != nil {
		return protocol.ChildReceipt{}, rpcErr(method, fmt.Errorf("publish the parent's branch: %w", err))
	}
	if p.parent, err = s.cfg.Self(ctx, p.parent.ID); err != nil {
		return protocol.ChildReceipt{}, rpcErr(method, err)
	}
	c := &domain.ChildReservation{
		ParentRunID: p.parent.ID, RootRunID: p.root, TreeKey: p.treeKey, WorkspaceID: p.parent.WorkspaceID,
		OwnerID: p.owner, AccountID: spec.account, AccountLogin: spec.login, Harness: spec.harness, Mode: spec.mode, Model: spec.model,
		Purpose: req.Purpose, Task: req.Task, BaseCommit: base, BaseBranch: p.parent.Branch,
		Fallback: spec.fallback, IdempotencyKey: req.IdempotencyKey, RequestHash: requestHash(req),
	}
	counts, err := s.cfg.Store.ChildCounts(ctx, p.parent.ID)
	if err != nil {
		return protocol.ChildReceipt{}, rpcErr(method, err)
	}
	// A spare session that waits for a subsession of this kind becomes it,
	// unless the subsession waits for one of its parent's to finish: the
	// spare would be kept from the member's other sessions until then.
	// A subsession that runs beside its parent, in the parent's VM, takes
	// no spare: it needs no VM. Its launch decides again, with the account
	// it ends on.
	beside := s.cfg.Runs.HelperPlacement(ctx, p.parent, c.OwnerID, domain.Account{Member: c.AccountID, Login: c.AccountLogin}, c.Harness, c.Mode, p.parent.Permission, p.limits.MaxLive) == ""
	var spare domain.RunID
	if !beside && counts.Busy+counts.Queued < p.limits.MaxLive {
		spare = s.cfg.Runs.ReserveSpare(ctx, c.WorkspaceID, c.OwnerID, c.Task, c.Harness, c.Mode, func() (domain.MemberID, domain.LaunchOptions, error) {
			return s.launchOf(ctx, p, c, func() (*domain.Run, error) { return p.parent, nil })
		})
	}
	c.RunID = spare
	reserved, replay, err := s.cfg.Store.ReserveChild(ctx, c)
	if spare != "" && (err != nil || reserved.RunID != spare) {
		s.cfg.Runs.DropReservedSpare(p.owner, spare)
	}
	if err != nil {
		return protocol.ChildReceipt{}, rpcErr(method, err)
	}
	if replay && !sameStart(reserved, req) {
		return protocol.ChildReceipt{}, idempotencyConflict(req.IdempotencyKey)
	}
	s.publish(ctx, run, "")
	s.Kick()
	return s.receipt(ctx, reserved, nil)
}

// priorStart returns the reservation a retried start already made, so a
// retry never re-runs policy that may since have changed.
func (s *Service) priorStart(ctx context.Context, run domain.RunID, req protocol.ChildStartParams) (*domain.ChildReservation, error) {
	kids, err := s.cfg.Store.ListChildren(ctx, run)
	if err != nil {
		return nil, err
	}
	for _, c := range kids {
		if c.IdempotencyKey == req.IdempotencyKey {
			if !sameStart(c, req) {
				return nil, idempotencyConflict(req.IdempotencyKey)
			}
			return c, nil
		}
	}
	return nil, nil
}

func sameStart(c *domain.ChildReservation, req protocol.ChildStartParams) bool {
	return c.RequestHash == requestHash(req)
}

// requestHash fingerprints everything a start request asks for but its key.
func requestHash(req protocol.ChildStartParams) string {
	req.IdempotencyKey = ""
	raw, _ := json.Marshal(req)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func idempotencyConflict(key string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("child.start: idempotency key %q already started a different subsession; use a new key", key)}
}

func (s *Service) receipt(ctx context.Context, c *domain.ChildReservation, err error) (protocol.ChildReceipt, error) {
	if err != nil {
		return protocol.ChildReceipt{}, rpcErr(protocol.MethodChildStart, err)
	}
	child, err := s.wire(ctx, c)
	if err != nil {
		return protocol.ChildReceipt{}, rpcErr(protocol.MethodChildStart, err)
	}
	next := startNext
	switch {
	case child.State == protocol.ChildQueued && child.Error != "":
		next = "Waiting to start, which it does by itself when the server has room. " + next + " The server's refusal: " + child.Error
	case child.State == protocol.ChildQueued:
		next = "Queued until one of this session's subsessions finishes (" + s.cfg.Runs.RunCLI(ctx, c.ParentRunID) + " subsession options shows the limits). " + next
	}
	return protocol.ChildReceipt{Child: child, Next: next}, nil
}

// admit checks the owner may launch on account and the budget admits them,
// as every launch does.
func (s *Service) admit(ctx context.Context, p *policy, account domain.MemberID) error {
	if err := s.lockAdmission(ctx); err != nil {
		return err
	}
	_, err := s.cfg.Authorize(ctx, s.cfg.Store, p.owner, string(account), p.workspaces())
	s.cfg.AuthorizationMu.Unlock()
	if err != nil {
		return err
	}
	if s.cfg.Cost != nil {
		if cost := s.cfg.Cost(); cost != nil {
			return cost.Admit(ctx, p.parent.WorkspaceID, p.owner)
		}
	}
	return nil
}

func (s *Service) list(ctx context.Context, run domain.RunID, req protocol.ChildListParams) (protocol.ChildListResult, error) {
	if req.RunID != "" {
		c, perr := s.ownChild(ctx, run, req.RunID, protocol.MethodChildList)
		if perr != nil {
			return protocol.ChildListResult{}, perr
		}
		child, err := s.wire(ctx, c)
		if err != nil {
			return protocol.ChildListResult{}, rpcErr(protocol.MethodChildList, err)
		}
		return protocol.ChildListResult{Children: []protocol.Child{child}}, nil
	}
	kids, err := s.cfg.Store.ListChildren(ctx, run)
	if err != nil {
		return protocol.ChildListResult{}, rpcErr(protocol.MethodChildList, err)
	}
	out := protocol.ChildListResult{Children: make([]protocol.Child, 0, len(kids))}
	for _, c := range kids {
		child, err := s.wire(ctx, c)
		if err != nil {
			return protocol.ChildListResult{}, rpcErr(protocol.MethodChildList, err)
		}
		out.Children = append(out.Children, child)
	}
	return out, nil
}

// ownChild is run's direct child id, or a not-found error naming it.
func (s *Service) ownChild(ctx context.Context, run domain.RunID, id, method string) (*domain.ChildReservation, *protocol.Error) {
	c, err := s.cfg.Store.GetChild(ctx, domain.RunID(id))
	if errors.Is(err, store.ErrNotFound) || (err == nil && c.ParentRunID != run) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: session %s is not a subsession of session %s", method, id, run)}
	}
	if err != nil {
		return nil, rpcErr(method, err)
	}
	return c, nil
}

func (s *Service) cancelChild(ctx context.Context, c *domain.ChildReservation) (protocol.Child, error) {
	// The child's own admission holds this lock until the scheduler knows
	// the run, so a cancel that waits for it cannot be lost to a launch in
	// between. The lock is released before the stop, which reads the
	// relation again before it records the child's end: a handoff is
	// excluded up to that read, not through the end after it.
	if err := s.lockAdmission(ctx); err != nil {
		return protocol.Child{}, rpcErr(protocol.MethodChildCancel, err)
	}
	fresh, err := s.attached(ctx, c.RunID)
	s.cfg.AuthorizationMu.Unlock()
	if err != nil {
		return protocol.Child{}, rpcErr(protocol.MethodChildCancel, err)
	}
	// A resume that waits for room must not start after this answer.
	if _, err := s.cfg.Store.DropChildResume(ctx, c.RunID, ""); err != nil {
		return protocol.Child{}, rpcErr(protocol.MethodChildCancel, err)
	}
	if err := s.stop(ctx, fresh, false); err != nil {
		return protocol.Child{}, rpcErr(protocol.MethodChildCancel, err)
	}
	return s.wireOrErr(ctx, c.RunID, protocol.MethodChildCancel)
}

// lockAdmission takes the server's admission lock for an agent's call,
// which stops waiting when the agent does.
func (s *Service) lockAdmission(ctx context.Context) error {
	if err := s.cfg.AuthorizationMu.LockContext(ctx); err != nil {
		return fmt.Errorf("wait for a session admission in progress: %w", err)
	}
	return nil
}

// attached is the child's reservation, or the refusal of one a handoff
// detached from its parent.
func (s *Service) attached(ctx context.Context, id domain.RunID) (*domain.ChildReservation, error) {
	c, err := s.cfg.Store.GetChild(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.Detached {
		return nil, denied("subsession %s is detached and runs on its own", id)
	}
	return c, nil
}

// stillAttached is attached's refusal, for the scheduler to ask where it
// acts on the child, which can be after the parent's call has ended.
func (s *Service) stillAttached(ctx context.Context, id domain.RunID) func() error {
	ctx = context.WithoutCancel(ctx)
	return func() error {
		checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, err := s.attached(checkCtx, id)
		return err
	}
}

// stop cancels a queued child or stops a started one on its parent's say-so;
// settle is set for the children of an ended parent.
func (s *Service) stop(ctx context.Context, c *domain.ChildReservation, settle bool) error {
	switch c.State {
	case domain.ChildQueued:
		if _, err := s.attached(ctx, c.RunID); err != nil {
			return err
		}
		err := s.cfg.Store.SetAttachedChildState(ctx, c.RunID, domain.ChildCancelled, "cancelled before it started", domain.ChildQueued)
		if err == nil {
			s.cfg.Runs.DropReservedSpare(c.OwnerID, c.RunID)
			s.countWaitEnd(ctx, c, "cancelled", s.cfg.Now())
			s.publish(ctx, c.ParentRunID, "")
		}
		if !errors.Is(err, store.ErrConflict) {
			return err
		}
		fresh, getErr := s.cfg.Store.GetChild(ctx, c.RunID)
		if getErr != nil {
			return getErr
		}
		return s.stop(ctx, fresh, settle)
	case domain.ChildLaunching, domain.ChildStarted:
		_, err := s.cfg.Store.GetRun(ctx, c.RunID)
		if errors.Is(err, store.ErrNotFound) {
			return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("subsession %s is starting; cancel it again in a few seconds", c.RunID)}
		}
		if err != nil {
			return err
		}
		// An ended run may still be ending: the scheduler answers for that.
		if settle {
			return s.cfg.Runs.SettleForParent(ctx, c.RunID, c.ParentRunID, s.stillAttached(ctx, c.RunID))
		}
		return s.cfg.Runs.StopForParent(ctx, c.RunID, c.ParentRunID, s.stillAttached(ctx, c.RunID))
	}
	return nil
}

func (s *Service) fetch(ctx context.Context, c *domain.ChildReservation) (protocol.ChildFetchResult, error) {
	const method = protocol.MethodChildFetch
	if c.State != domain.ChildStarted {
		return protocol.ChildFetchResult{}, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: subsession %s has not started", method, c.RunID)}
	}
	var r *domain.Run
	var tree artifact.Receipt
	var captured bool
	read := func() (err error) {
		if r, err = s.cfg.Store.GetRun(ctx, c.RunID); err != nil || r.SandboxReleasedAt == nil {
			return err
		}
		// A released checkout can have a private commit even when the
		// workspace branch now names another commit or is gone.
		if tree, captured, err = s.cfg.Store.ReleasedTree(ctx, r.ID); err != nil {
			return fmt.Errorf("read the subsession's release receipt: %w", err)
		}
		if captured && (tree.Run != r.ID || tree.Checkout != r.ID || tree.Generation != r.VMGeneration || tree.Kind != "tree") {
			return errors.New("the release receipt does not match the subsession")
		}
		return nil
	}
	err := read()
	if err != nil {
		return protocol.ChildFetchResult{}, rpcErr(method, err)
	}
	// Release and close publish before removing the checkout. A kept
	// checkout may still hold commits the workspace refused.
	if _, err = s.attached(ctx, c.RunID); err != nil {
		return protocol.ChildFetchResult{}, rpcErr(method, err)
	}
	// A subsession beside its parent has no checkout the git engine could
	// publish from: the scheduler publishes what its tree holds.
	beside, err := s.cfg.Runs.PublishHelper(ctx, c.RunID)
	if !beside && err == nil && !r.Status.Terminal() && r.SandboxReleasedAt == nil {
		// The tree of a subsession beside its parent may have been removed
		// since the run was read, which leaves it no checkout either.
		if err = read(); err != nil {
			return protocol.ChildFetchResult{}, rpcErr(method, err)
		}
	}
	if err != nil {
		return protocol.ChildFetchResult{}, rpcErr(method, fmt.Errorf("publish the subsession's branch: %w", err))
	}
	returned, lost, err := s.savedWork(ctx, r)
	if err != nil {
		return protocol.ChildFetchResult{}, rpcErr(method, err)
	}
	switch {
	case beside:
	case !r.Status.Terminal() && r.SandboxReleasedAt == nil:
		// Open again, it can have gone on from the commit it returned at
		// before its return is settled.
		var head string
		if head, err = s.cfg.Git.PublishRunBranch(ctx, c.RunID); lost != nil && head != lost.Commit {
			lost = nil
		}
	case !captured && !returned:
		if err = s.cfg.Git.PublishKeptBranch(ctx, c.RunID); err != nil {
			return protocol.ChildFetchResult{}, rpcErr(method, fmt.Errorf("publish the subsession's kept commits: %w", err))
		}
	}
	if err != nil {
		return protocol.ChildFetchResult{}, rpcErr(method, fmt.Errorf("publish the subsession's branch: %w", err))
	}
	if _, err = s.attached(ctx, c.RunID); err != nil {
		return protocol.ChildFetchResult{}, rpcErr(method, err)
	}
	ref := "refs/remotes/children/" + string(c.RunID)
	var commit string
	if lost != nil {
		commit, err = s.cfg.Git.FetchSaved(ctx, *lost, c.ParentRunID, ref)
	} else if captured {
		commit, err = s.cfg.Git.FetchCaptured(ctx, r.WorkspaceID, tree, c.ParentRunID, ref)
	} else {
		commit, err = s.cfg.Git.FetchRunBranch(ctx, r.WorkspaceID, r.Branch, c.ParentRunID, ref)
	}
	if err != nil {
		return protocol.ChildFetchResult{}, rpcErr(method, err)
	}
	return protocol.ChildFetchResult{Ref: ref, Commit: commit}, nil
}

// ended refuses method for a child that has not ended: an open one's
// checkout is its own.
func (s *Service) ended(ctx context.Context, c *domain.ChildReservation, method string) error {
	run, err := s.cfg.Store.GetRun(ctx, c.RunID)
	if errors.Is(err, store.ErrNotFound) {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: subsession %s never started, so it has no checkout", method, c.RunID)}
	}
	if err != nil {
		return rpcErr(method, err)
	}
	if run.Machine != "" {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: subsession %s is on machine %q, and this server keeps no checkout of a session on another machine", method, c.RunID, run.Machine)}
	}
	if !run.Status.Terminal() {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: subsession %s has not ended (%s); end it first with %s subsession cancel --run-id %s", method, c.RunID, run.Status, s.cfg.Runs.RunCLI(ctx, c.ParentRunID), c.RunID)}
	}
	return nil
}

func (s *Service) discard(ctx context.Context, c *domain.ChildReservation) (protocol.ChildDiscardResult, error) {
	const method = protocol.MethodChildDiscard
	if err := s.ended(ctx, c, method); err != nil {
		return protocol.ChildDiscardResult{}, err
	}
	// Once begun, a discard goes on whatever its caller does: half of one
	// leaves some of the checkouts gone and their rows standing.
	held, err := s.cfg.Runs.DiscardKeptForParent(context.WithoutCancel(ctx), c.RunID, c.ParentRunID, s.stillAttached(ctx, c.RunID))
	if err != nil {
		return protocol.ChildDiscardResult{}, rpcErr(method, err)
	}
	return protocol.ChildDiscardResult{RunID: string(c.RunID), Discarded: held}, nil
}

func (s *Service) wireOrErr(ctx context.Context, id domain.RunID, method string) (protocol.Child, error) {
	c, err := s.cfg.Store.GetChild(ctx, id)
	if err != nil {
		return protocol.Child{}, rpcErr(method, err)
	}
	child, err := s.wire(ctx, c)
	if err != nil {
		return protocol.Child{}, rpcErr(method, err)
	}
	return child, nil
}

// wire describes c with its run's live state and its latest report.
func (s *Service) wire(ctx context.Context, c *domain.ChildReservation) (protocol.Child, error) {
	out := protocol.Child{
		RunID: string(c.RunID), ParentRunID: string(c.ParentRunID), RootRunID: string(c.RootRunID),
		Purpose: c.Purpose, Harness: c.Harness, Mode: modeName(c.Mode), Model: c.Model, OwnerID: string(c.OwnerID),
		AccountMemberID: string(c.AccountID), Detached: c.Detached, BaseCommit: c.BaseCommit, Error: c.Error,
		CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339),
	}
	switch c.State {
	case domain.ChildQueued:
		out.State = protocol.ChildQueued
	case domain.ChildLaunching:
		out.State = protocol.ChildStarting
	case domain.ChildCancelled:
		out.State = protocol.ChildCancelled
	case domain.ChildRefused:
		out.State = protocol.ChildRefused
	default:
		r, err := s.cfg.Store.GetRun(ctx, c.RunID)
		if errors.Is(err, store.ErrNotFound) {
			out.State = protocol.ChildEnded
			break
		}
		if err != nil {
			return protocol.Child{}, err
		}
		out.State, out.Branch, out.AccountMemberID, out.Model = childState(r), r.Branch, string(r.AccountMember()), r.Model
		if r.Status.Terminal() && r.FinishedAt != nil {
			out.EndedAt = r.FinishedAt.UTC().Format(time.RFC3339)
		}
		if stopped(r.Activity, r.Reason) {
			out.Error = r.Reason
		}
		out.KeptOpen = r.KeptOpen
		if r.Status.Terminal() {
			rows, err := s.cfg.Store.ListPublishRefusals(ctx, c.RunID)
			if err != nil {
				return protocol.Child{}, err
			}
			for _, row := range rows {
				if row.Outcome == domain.PublishCheckoutKept {
					out.KeptCheckouts = append(out.KeptCheckouts, protocol.ChildKept{Branch: row.Branch, Reason: row.Failure, Bytes: row.CheckoutBytes()})
				}
			}
		}
	}
	if report, err := s.cfg.Store.LatestCoordReport(ctx, c.RunID); err == nil && report != nil {
		out.Report = &protocol.ChildReport{Outcome: string(report.Outcome), Summary: report.Summary, At: report.CreatedAt.UTC().Format(time.RFC3339)}
		reported, reportedErr := s.cfg.Store.ChildReported(ctx, c.RunID)
		if reportedErr != nil {
			return protocol.Child{}, reportedErr
		}
		if reported && (out.State == protocol.ChildWorking || out.State == protocol.ChildWaiting || out.State == protocol.ChildDisconnected || out.State == protocol.ChildEnded) {
			switch report.Outcome {
			case store.CoordOutcomeSuccess:
				out.State = protocol.ChildFinished
			case store.CoordOutcomeFailure:
				out.State = protocol.ChildFailed
			}
		}
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return protocol.Child{}, err
	}
	costs, err := s.cfg.Store.ListRunCosts(ctx, c.RunID)
	if err != nil {
		return protocol.Child{}, err
	}
	var total float64
	metered := false
	for _, row := range costs {
		if row.Metered {
			metered, total = true, total+row.CostUSD
		}
	}
	if metered {
		out.CostUSD = &total
	}
	return out, nil
}

func childState(r *domain.Run) string {
	switch {
	case r.Status == domain.RunQueued || r.Status == domain.RunProvisioning:
		return protocol.ChildStarting
	case r.Status == domain.RunFailed:
		return protocol.ChildFailed
	case r.Status.Terminal():
		return protocol.ChildEnded
	}
	switch r.Activity {
	case domain.ActivityFinished, domain.ActivityAnswered:
		return protocol.ChildFinished
	case domain.ActivityFailed:
		return protocol.ChildFailed
	case domain.ActivityNeedsYou:
		return protocol.ChildNeedsYou
	case domain.ActivityDisconnected:
		return protocol.ChildDisconnected
	case domain.ActivityWaiting, domain.ActivityWaitingAgents, domain.ActivityIdle:
		return protocol.ChildWaiting
	}
	return protocol.ChildWorking
}
