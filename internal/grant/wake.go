package grant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Recorded: a wake's answer to the member's own open item, kept as the
// Assistant's pick. Nothing runs and no card is raised.
const Recorded = Refuse + 1

// Door is the kind of turn a call came through.
type Door string

const (
	DoorPerson    Door = "person"
	DoorConnector Door = "connector"
	// DoorWake is a turn the Assistant started on its own.
	DoorWake Door = "wake"
)

// The states of a wake in which its calls are decided.
const (
	wakeStarting = "starting"
	wakeRunning  = "running"
)

// reversible are the methods a person's turn makes without a card. A wake
// has no person to vouch for them.
var reversible = []string{protocol.MethodRunPause, protocol.MethodRunResume, protocol.MethodWatchCreate, protocol.MethodWatchUpdate}

// heldText is the refusal while the member's approvals wait to be resumed
// after they turned the Assistant off.
const heldText = "held since you turned the Assistant off: review what resumes in Settings → Assistant"

// InputRequest is a session's input request as the wake door reads it:
// its kind (permission, question, form, extension_ui), its state (open
// while it waits) and the options it offers now.
type InputRequest struct {
	Kind    string
	State   string
	Options []InputOption
}

// InputOption is an option of an input request; Kind is the agent's
// option kind (allow_once, allow_always, reject_once, reject_always) or "".
type InputOption struct {
	ID, Kind string
}

// lasting are the option kinds that make a standing choice.
var lasting = []string{"allow_always", "reject_always"}

const lastingText = "a choice that lasts is made only by a person"

// WakeFacts is what the wake door reads besides Store.
type WakeFacts interface {
	// WakeState is the state of the wake batch.
	WakeState(ctx context.Context, batch string) (string, error)
	AssistantOff(ctx context.Context, member domain.MemberID) (bool, error)
	AssistantHeld(ctx context.Context, member domain.MemberID) (bool, error)
	// InputRequest is request of run; store.ErrNotFound when run never had it.
	InputRequest(ctx context.Context, run domain.RunID, request string) (*InputRequest, error)
	// OwnsWorkspace is whether member owns workspace.
	OwnsWorkspace(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (bool, error)
	// Watch is watch id; store.ErrNotFound when there is none.
	Watch(ctx context.Context, id string) (*store.Watch, error)
	// RunPullRequests are the pull requests recorded for run.
	RunPullRequests(ctx context.Context, run domain.RunID) ([]*store.RunPullRequest, error)
}

// DoorCall is a call and the door it came through; Batch is the wake id
// for DoorWake.
type DoorCall struct {
	Call
	Door  Door
	Batch string
}

// DoorDecision is a decision and, for Recorded, the key of the item the
// pick is for: question:<id> or permission:<run>:<request>.
type DoorDecision struct {
	Decision
	ItemKey string
}

// Doors decides a call by its door: a person's or a connector's turn by
// Decide, a wake by the wake door, and any other door is refused.
type Doors struct {
	Decider *Decider
	Facts   WakeFacts
	// WakeOn is the server's assistant-wake option.
	WakeOn bool
}

// Decide decides c by its door.
func (d *Doors) Decide(ctx context.Context, c DoorCall) (DoorDecision, error) {
	switch c.Door {
	case DoorPerson, DoorConnector:
		dec, err := d.Decider.Decide(ctx, c.Call)
		return DoorDecision{Decision: dec}, err
	case DoorWake:
		return d.wake(ctx, c)
	}
	return refused("calls through door " + string(c.Door) + " are never decided alone"), nil
}

// wakeItem is the open item a wake's answer is for.
type wakeItem struct {
	key, name, state string
	options          []string
	// fits is false when the call's method does not answer this kind of
	// item.
	fits bool
	// lasting are the options that make a standing choice.
	lasting []string
}

// oneTime are the permission option kinds that decide only the request.
var oneTime = []string{"allow_once", "reject_once"}

// watchStates are the states a watch may be in.
var watchStates = []string{protocol.WatchActive, protocol.WatchPaused, protocol.WatchError, protocol.WatchDone, protocol.WatchExpired}

// wake is the wake door: the first check that applies decides. No call
// passes; an answer on the member's own open item is Recorded, and what a
// card could pass parks.
func (d *Doors) wake(ctx context.Context, c DoorCall) (DoorDecision, error) {
	if !d.WakeOn {
		return refused("the turn your Assistant started on its own has ended"), nil
	}
	state, err := d.Facts.WakeState(ctx, c.Batch)
	if err != nil {
		return readFault(err, "the state of "+c.Batch)
	}
	if state != wakeStarting && state != wakeRunning {
		return refused("the turn your Assistant started on its own has ended"), nil
	}
	_, isRestricted, ok := Capability(c.Method, c.Confirmed)
	switch {
	case isRestricted:
		return refused(c.Method + " is never done in a turn your Assistant started on its own"), nil
	case !ok:
		return refused(c.Method + " has no rule for turns your Assistant starts on its own"), nil
	case slices.Contains(reversible, c.Method):
		return refused("a turn your Assistant started on its own changes nothing without a card, and " + c.Method + " has none"), nil
	}
	answers := c.Method == protocol.MethodQuestionAnswer || c.Method == protocol.MethodRunInputRespond

	var run *domain.Run
	var item *wakeItem
	var workspaces []domain.WorkspaceID
	var target string
	switch c.Method {
	case protocol.MethodQuestionAnswer:
		p, bad := params[protocol.QuestionAnswerParams](c)
		if bad != nil {
			return *bad, nil
		}
		q, qerr := d.Decider.Store.QuestionByID(ctx, p.QuestionID)
		if errors.Is(qerr, store.ErrNotFound) {
			return refused("question " + p.QuestionID + " is not your own"), nil
		}
		if qerr != nil {
			return readFault(qerr, "question "+p.QuestionID)
		}
		item = questionItem(q, true)
		target = string(q.RunID)
	case protocol.MethodRunLaunch:
		p, bad := params[protocol.RunLaunchParams](c)
		if bad != nil {
			return *bad, nil
		}
		if p.WorkspaceID == "" {
			return refused("the call names no workspace of your own"), nil
		}
		if !ownAccounts(c.Member, p.AccountMemberID, p.FallbackAccountMemberIDs, p.NoFallback) {
			return refused("the launch may move to an account that is not your own"), nil
		}
		workspaces = append(workspaces, domain.WorkspaceID(p.WorkspaceID))
		for _, id := range p.ExtraWorkspaceIDs {
			workspaces = append(workspaces, domain.WorkspaceID(id))
		}
	case protocol.MethodWatchDelete:
		p, bad := params[protocol.WatchIDParams](c)
		if bad != nil {
			return *bad, nil
		}
		wt, werr := d.Facts.Watch(ctx, p.WatchID)
		if errors.Is(werr, store.ErrNotFound) || werr == nil && (wt.MemberID != c.Member || wt.OwnerRunID != "" ||
			wt.TargetKind != protocol.WatchTargetRun || wt.RunID == "" || !slices.Contains(watchStates, wt.State)) {
			return refused("watch " + p.WatchID + " is not your own"), nil
		}
		if werr != nil {
			return readFault(werr, "watch "+p.WatchID)
		}
		if wt.Held && wt.State != protocol.WatchDone && wt.State != protocol.WatchExpired {
			return refused("watch " + p.WatchID + " is kept by your grant while it watches"), nil
		}
		target = string(wt.RunID)
	default:
		p, bad := params[struct {
			RunID string `json:"run_id"`
		}](c)
		if bad != nil {
			return *bad, nil
		}
		if p.RunID == "" {
			return refused("the call names no session of your own"), nil
		}
		target = p.RunID
	}
	if target != "" {
		r, rerr := d.Decider.Store.GetRun(ctx, domain.RunID(target))
		if errors.Is(rerr, store.ErrNotFound) {
			return refused("session " + target + " is not your own"), nil
		}
		if rerr != nil {
			return readFault(rerr, "session "+target)
		}
		run = r
		workspaces = append([]domain.WorkspaceID{run.WorkspaceID}, run.ExtraWorkspaces()...)
	}
	if c.OtherMember && run == nil {
		return refused("the call acts for another member"), nil
	}
	if c.OtherMember || run != nil && (run.MemberID != c.Member || run.AdoptionNeeded) {
		return refused("session " + target + " is not your own"), nil
	}
	if refusal, ferr := d.targets(ctx, c, run); refusal != nil || ferr != nil {
		return *refusal, ferr
	}
	if c.Method == protocol.MethodRunInputRespond {
		p, bad := params[protocol.RunInputRespondParams](c)
		if bad != nil {
			return *bad, nil
		}
		var refusal *DoorDecision
		item, refusal, err = d.inputItem(ctx, run.ID, p.RequestID)
		if refusal != nil || err != nil {
			return *refusal, err
		}
	}
	if !answers {
		for _, ws := range workspaces {
			owns, oerr := d.Facts.OwnsWorkspace(ctx, c.Member, ws)
			if oerr != nil {
				return readFault(oerr, "who owns "+string(ws))
			}
			if !owns {
				return refused("workspace " + string(ws) + " is not your own"), nil
			}
		}
	}

	off, err := d.Facts.AssistantOff(ctx, c.Member)
	if err != nil {
		return readFault(err, "whether the Assistant is off")
	}
	if off {
		return refused("the Assistant is off"), nil
	}
	held, err := d.Facts.AssistantHeld(ctx, c.Member)
	if err != nil {
		return readFault(err, "whether approvals are held")
	}
	if held {
		return refused(heldText), nil
	}
	pause, err := d.Decider.Store.GetPause(ctx, c.Member)
	if err != nil {
		return readFault(err, "the Pause")
	}
	if pause != nil {
		return refused(paused(pause).Reason), nil
	}
	for _, ws := range workspaces {
		a, aerr := d.Decider.Store.DelegateAuthority(ctx, c.Member, ws)
		if errors.Is(aerr, store.ErrNotFound) {
			return refused("workspace " + string(ws) + " not found"), nil
		}
		if aerr != nil {
			return readFault(aerr, "the grant in "+string(ws))
		}
		if a.Pause != nil {
			return refused(paused(a.Pause).Reason), nil
		}
		if a.Grant != nil && a.Grant.Revoked {
			return refused("your grant in workspace " + string(ws) + " is revoked"), nil
		}
	}
	if dec, stop, perr := d.Decider.pausedRefusal(ctx, c.Member, workspaces); stop {
		return DoorDecision{Decision: dec}, perr
	}

	if item == nil {
		return DoorDecision{Decision: Decision{Kind: Park, Reason: "a turn your Assistant started on its own changes nothing without a card"}}, nil
	}
	if item.state != protocol.QuestionOpen {
		return refused(item.name + " is " + item.state + "; nothing to prepare"), nil
	}
	if c.Method == protocol.MethodRunInputRespond {
		p, _ := params[protocol.RunInputRespondParams](c)
		if p.Always != "" || len(p.Values) > 0 {
			return refused(lastingText), nil
		}
	}
	option := pickedOption(c)
	if slices.Contains(item.lasting, option) {
		return refused(lastingText), nil
	}
	if !item.fits || option == "" || !slices.Contains(item.options, option) {
		if option == "" {
			option = "an answer in words"
		}
		return refused(option + " is not an option of " + item.name + " now"), nil
	}
	return DoorDecision{Decision: Decision{Kind: Recorded}, ItemKey: item.key}, nil
}

// targets checks what a call on the member's own run names besides the
// run: a message only into a session that has not ended, a room post as a
// comment in the session's workspace, a relaunch on the member's own
// account, and a pull request of the session's own checkouts.
func (d *Doors) targets(ctx context.Context, c DoorCall, run *domain.Run) (*DoorDecision, error) {
	no := func(reason string) (*DoorDecision, error) {
		dec := refused(reason)
		return &dec, nil
	}
	switch c.Method {
	case protocol.MethodRunInject:
		if !run.Status.Valid() || run.Status.Terminal() {
			return no("session " + string(run.ID) + " is " + string(run.Status) + "; nothing is sent to it")
		}
	case protocol.MethodRunRoomPost:
		p, bad := params[protocol.RunRoomPostParams](c)
		if bad != nil {
			return bad, nil
		}
		if p.Kind != protocol.RoomMessageComment {
			return no("a turn your Assistant started on its own posts only comments")
		}
		if domain.WorkspaceID(p.WorkspaceID) != run.WorkspaceID {
			return no("the call does not name session " + string(run.ID) + "'s workspace")
		}
	case protocol.MethodRunRelaunch:
		p, bad := params[protocol.RunResumeParams](c)
		if bad != nil {
			return bad, nil
		}
		account := cmp.Or(p.AccountMemberID, string(run.AccountMember()))
		var order []string
		for _, m := range run.Fallback.Order {
			order = append(order, string(m))
		}
		if !ownAccounts(c.Member, account, order, run.Fallback.Disabled) {
			return no("the session may reopen on an account that is not your own")
		}
	case protocol.MethodRunPRCreate, protocol.MethodRunPRMerge:
		p, bad := params[struct {
			Repo       string `json:"repo"`
			Repository string `json:"repository"`
			Number     int    `json:"number"`
		}](c)
		if bad != nil {
			return bad, nil
		}
		checkout := domain.WorkspaceID(p.Repo)
		if checkout == run.WorkspaceID {
			checkout = ""
		}
		if _, ok := run.ExtraRepo(checkout); checkout != "" && !ok {
			return no("repo " + p.Repo + " is not one of session " + string(run.ID) + "'s repos")
		}
		if c.Method == protocol.MethodRunPRCreate {
			return nil, nil
		}
		prs, err := d.Facts.RunPullRequests(ctx, run.ID)
		if err != nil {
			dec, ferr := readFault(err, "the pull requests of session "+string(run.ID))
			return &dec, ferr
		}
		var chosen *store.RunPullRequest
		for _, pr := range prs {
			implicit := p.Repository == "" && p.Number == 0
			if pr.RepoWorkspace == checkout && (implicit || strings.EqualFold(pr.Repository, p.Repository) && pr.Number == p.Number) {
				chosen = pr
				break
			}
		}
		if chosen == nil || !strings.EqualFold(chosen.State, "open") {
			return no("the call does not name an open pull request of session " + string(run.ID))
		}
	}
	return nil, nil
}

// inputItem is request of run as the item a run.input.respond answers: an
// input request, or else a question of run the call names by its id, which
// the method does not answer. Of a permission request, only an option
// whose id is offered once, as a one-time choice, may be picked.
func (d *Doors) inputItem(ctx context.Context, run domain.RunID, request string) (*wakeItem, *DoorDecision, error) {
	r, err := d.Facts.InputRequest(ctx, run, request)
	if err == nil {
		item := &wakeItem{key: "permission:" + string(run) + ":" + request, name: "request " + request,
			state: r.State, fits: r.Kind == "permission"}
		for _, o := range r.Options {
			offers := 0
			for _, other := range r.Options {
				if other.ID == o.ID {
					offers++
				}
			}
			switch {
			case slices.Contains(lasting, o.Kind):
				item.lasting = append(item.lasting, o.ID)
			case slices.Contains(oneTime, o.Kind) && offers == 1:
				item.options = append(item.options, o.ID)
			}
		}
		if item.fits {
			item.name = "permission request " + request
		}
		return item, nil, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		dec, ferr := readFault(err, "request "+request+" of session "+string(run))
		return nil, &dec, ferr
	}
	q, err := d.Decider.Store.QuestionByID(ctx, request)
	if errors.Is(err, store.ErrNotFound) || err == nil && q.RunID != run {
		dec := refused("request " + request + " is not your own")
		return nil, &dec, nil
	}
	if err != nil {
		dec, ferr := readFault(err, "question "+request)
		return nil, &dec, ferr
	}
	return questionItem(q, false), nil, nil
}

func questionItem(q *store.Question, fits bool) *wakeItem {
	item := &wakeItem{key: domain.QuestionNeed(q.ID), name: "question " + q.ID, state: q.State, fits: fits}
	for _, o := range q.Options {
		item.options = append(item.options, o.ID)
	}
	return item
}

// ownAccounts reports whether a launch on account with fallback stays on
// member's own account: it names no other account, and falls back to none
// or only to member's.
func ownAccounts(member domain.MemberID, account string, fallback []string, noFallback bool) bool {
	own := func(id string) bool { return id == string(member) }
	if account != "" && !own(account) || slices.ContainsFunc(fallback, func(id string) bool { return !own(id) }) {
		return false
	}
	return noFallback || len(fallback) > 0
}

// pickedOption is the option c's answer names, "" for an answer in words.
func pickedOption(c DoorCall) string {
	if c.Method == protocol.MethodRunInputRespond {
		p, _ := params[protocol.RunInputRespondParams](c)
		return p.OptionID
	}
	p, _ := params[protocol.QuestionAnswerParams](c)
	if p.Text != "" {
		return ""
	}
	return p.OptionID
}

// params decodes c's parameters as T, or refuses a call whose parameters
// do not decode.
func params[T any](c DoorCall) (T, *DoorDecision) {
	p, err := protocol.DecodeParams[T](c.Params)
	if err != nil {
		dec := refused("its parameters could not be read: " + err.Error())
		return p, &dec
	}
	return p, nil
}

func refused(reason string) DoorDecision { return DoorDecision{Decision: refuse(reason)} }

// readFault refuses with the read's error as it is.
func readFault(err error, what string) (DoorDecision, error) {
	return refused(err.Error()), fmt.Errorf("grant: read %s: %w", what, err)
}
