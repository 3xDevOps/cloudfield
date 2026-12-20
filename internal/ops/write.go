package ops

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/linear"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// duplicateWindow is how long a launch with no idempotency key returns an
// identical launch of the member's instead of launching again.
const duplicateWindow = 60 * time.Second

// accountChoice is a launch's account and fallback policy, as
// aether_launch_options lists them.
type accountChoice struct {
	AccountMemberID          string   `json:"account_member_id,omitempty"`
	FallbackAccountMemberIDs []string `json:"fallback_account_member_ids,omitempty"`
	NoFallback               bool     `json:"no_fallback,omitempty"`
	ExtraWorkspaceIDs        []string `json:"extra_workspace_ids,omitempty"`
}

type connectorLaunchInput struct {
	WorkspaceID string            `json:"workspace_id"`
	Task        string            `json:"task,omitempty" jsonschema:"the user's request in their meaning: goal, every must-not; add no scope; prefix guesses Assumption:"`
	Harness     string            `json:"harness,omitempty"`
	Template    string            `json:"template,omitempty" jsonschema:"a saved template instead of task"`
	Params      map[string]string `json:"params,omitempty" jsonschema:"template placeholder values"`
	// TemplateVersion pins the template as aether_launch_options read it.
	TemplateVersion string `json:"template_version,omitempty" jsonschema:"refused if the template changed"`
	Mode            string `json:"mode,omitempty" jsonschema:"default acp if installed"`
	Model           string `json:"model,omitempty"`
	Effort          string `json:"effort,omitempty" jsonschema:"one of the agent's effort_levels"`
	Children        string `json:"children,omitempty" jsonschema:"may it start subsessions; default your setting"`
	Permission      string `json:"permission,omitempty" jsonschema:"default your saved tier"`
	Prompts         string `json:"permission_prompts,omitempty" jsonschema:"ask or allow ACP tool requests. Agent bypass stays on. Omit for user setting."`
	SavedDefaults   string `json:"saved_defaults,omitempty" jsonschema:"ignore sends only the given fields"`
	LinearIssueURL  string `json:"linear_issue_url,omitempty" jsonschema:"a linear.app issue URL; default the first one in task"`
	Branch          string `json:"branch,omitempty" jsonschema:"used as typed; omit to let the agent name it"`
	accountChoice
	// Reason is the assistant's, for the member's confirmation card; the
	// server never sees it.
	Reason         string `json:"reason,omitempty" jsonschema:"one line on why, shown to the member"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

type connectorMessageInput struct {
	RunID          string `json:"run_id"`
	Message        string `json:"message"`
	Steer          bool   `json:"steer,omitempty" jsonschema:"join an enhanced session's current turn"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

type answerInput struct {
	RunID    string         `json:"run_id"`
	AnswerID string         `json:"answer_id"`
	Answer   string         `json:"answer,omitempty"`
	OptionID string         `json:"option_id,omitempty"`
	Values   map[string]any `json:"values,omitempty"`
	Version  int            `json:"version,omitempty" jsonschema:"item's version"`
	// IdempotencyKey repeats a teammate answer safely; an agent's
	// question takes one answer, so a repeat finds nothing pending.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	Reason         string `json:"reason,omitempty" jsonschema:"one line on why, kept with your pick"`
}

type reviewInput struct {
	RunID       string   `json:"run_id,omitempty"`
	Action      string   `json:"action"`
	Acknowledge bool     `json:"acknowledge,omitempty"`
	All         bool     `json:"all,omitempty"`
	RunIDs      []string `json:"run_ids,omitempty"`
}

type decideInput struct {
	RunID    string `json:"run_id"`
	AnswerID string `json:"answer_id"`
	Decision string `json:"decision"`
	Action   string `json:"action,omitempty" jsonschema:"the item's untrusted.text, word for word"`
	Digest   string `json:"digest,omitempty" jsonschema:"for a long item, instead of action: from aether_read_request"`
	Always   bool   `json:"always,omitempty" jsonschema:"with allow: also allow later requests to use a tool, in this session and every subsession under it, without asking"`
	Reason   string `json:"reason,omitempty" jsonschema:"one line on why, kept with your pick"`
}

type stopInput struct {
	RunID       string `json:"run_id"`
	Outcome     string `json:"outcome,omitempty"`
	Acknowledge bool   `json:"acknowledge,omitempty"`
}

const idempotencyRule = " Reuse idempotency_key on a retry; "

const closeRule = " Refused on close warnings; show them to the user, then retry with acknowledge true."

// killRule follows closeRule in the description of the op that kills.
const killRule = " A kill without acknowledge is refused, with what it loses."

var writeOps = []Op{
	opOf("aether_launch_session", "Launch session", ScopeWrite, false, nextWorkspaces,
		"Use this when starting an agent on a task or saved template, one call per task; poll aether_get_session."+
			idempotencyRule+"without one, a repeat within 60s, of a template still starting or a launch waiting for room, returns the first, unless it sets permission_prompts or the first is an Enhanced session still starting. state waiting has no session yet: repeat the call.", launchRun).
		enum("mode", "tui", "headless", "acp").enum("children", "on", "off").
		enum("permission", string(domain.PermissionRoot), string(domain.PermissionDefault), string(domain.PermissionIsolated)).enum("saved_defaults", savedApply, savedIgnore).
		enum("permission_prompts", protocol.PermissionPromptsAsk, protocol.PermissionPromptsAllow).hints(false, true).hide(Connector, "reason", "effort").dailyOnly("permission_prompts", "branch", "effort").
		waiting().offer(TierConfirmed).calling(protocol.MethodServerInfo, protocol.MethodAccountList, protocol.MethodLaunchDefaultsGet, protocol.MethodAgentList, protocol.MethodRunList,
		protocol.MethodRunGet, protocol.MethodRunLaunch, protocol.MethodTemplateLaunch),
	opOf("aether_message_session", "Message session", ScopeWrite, false, nextRuns,
		"Use this when the user wants to tell a session's agent something, which cannot be taken back; it waits up to 45s if another member controls the session."+
			idempotencyRule+"aether_get_session with it later reads the message's state. Without one, a repeat within 60s of a message not refused is sent once.", messageRun).hints(true, true).
		offer(TierConfirmed).calling(protocol.MethodServerInfo, protocol.MethodRunInject),
	opOf("aether_answer", "Answer question", ScopeWrite, true, nextAttention,
		"Use this when an aether_needs_attention item's answer_with is aether_answer: option_id (and values) for an agent's question, else answer.", answer).hints(true, true).inWake("reason").
		offer(TierConfirmed).calling(protocol.MethodAttentionList, protocol.MethodRunRoomPost, protocol.MethodRunInputRespond, protocol.MethodRunGet,
		protocol.MethodRunRoomList, protocol.MethodQuestionAnswer),
	opOf("aether_pause_session", "Pause session", ScopeWrite, true, nextRuns,
		"Use this when the user wants an awake live session frozen until aether_resume_session. It keeps its memory. A pause is not use: after 48 hours unused the server removes a paused Standard or Enhanced session's sandbox; it stays open and paused until aether_resume_session starts a new one.", pauseRun(protocol.MethodRunPause, "Paused")).
		offer(TierReversible).calling(protocol.MethodServerInfo, protocol.MethodRunPause, protocol.MethodRunGet),
	opOf("aether_resume_session", "Resume session", ScopeWrite, true, nextRuns,
		"Use this when the user wants a paused, ended or no-sandbox session going again (an ended Background one as Standard), "+
			"or a Standard session's stopped agent started on its recorded conversation.", pauseRun(protocol.MethodRunResume, "Resumed")).hints(false, true).
		offer(TierReversible).calling(protocol.MethodServerInfo, protocol.MethodRunResume, protocol.MethodRunGet),
	opOf("aether_mark_reviewed", "Mark session reviewed", ScopeWrite, true, nextRuns,
		"Use this when the user has checked a session's reported success: complete accepts and closes it, later puts it off, not-yet says the work is not finished."+closeRule, markReviewed).
		enum("action", protocol.RunReviewComplete, protocol.RunReviewLater, protocol.RunReviewNotYet).hints(true, false).
		offer(TierConfirmed).behindAccess().hide(Assistant, "all", "run_ids").
		calling(protocol.MethodRunGet, protocol.MethodServerInfo, protocol.MethodRunCloseCheck, protocol.MethodRunReview).
		onConnector(" all takes every own one; warned ones return for run_ids.", protocol.MethodRunReviewFinished),
}

var controlOps = []Op{
	opOf("aether_decide_approval", "Decide approval", ScopeControl, true, nextAttention,
		"Use this when the user allows or denies a permission item from aether_needs_attention; an allowed action cannot be taken back. always only when the user asks for it in those words.", decideApproval).
		enum("decision", "allow", "deny").hints(true, true).hide(Assistant, "always", "digest").inWake("reason").
		offer(TierConfirmed).calling(protocol.MethodAttentionList, protocol.MethodServerInfo, protocol.MethodRunInputRespond),
	opOf("aether_stop_session", "Kill or close session", ScopeControl, true, nextRuns,
		"Use this when the user wants a session ended: its work is committed to its branch and its sandbox removed; aether_resume_session reopens it in a new one. Without outcome it is killed and ends abandoned, never a way to park one; with outcome it closes as merged or abandoned."+closeRule+killRule, stopRun).
		enum("outcome", "merged", "abandoned").hints(true, false).
		offer(TierConfirmed).calling(protocol.MethodServerInfo, protocol.MethodRunKill, protocol.MethodRunCloseCheck, protocol.MethodRunClose, protocol.MethodRunGet),
}

func launched(r protocol.Run, l links, book accountBook) map[string]any {
	return map[string]any{"run_id": r.ID, "state": r.Status, "url": l.run(r.ID), "launch": runReceipt(r, l, book),
		"next": nextAfterLaunch(r)}
}

func recent(at string, now time.Time) bool {
	created, err := time.Parse(time.RFC3339, at)
	return err == nil && now.Sub(created) < duplicateWindow
}

// launchLocks holds a mutex per member id. A member's keyless launch holds
// it from the duplicate check until its launch is in flight, so two
// overlapping retries through this server cannot both launch.
var launchLocks sync.Map

func lockLaunches(member string) func() {
	mu, _ := launchLocks.LoadOrStore(member, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}

// inflight maps a member's keyless launch still in flight, by method and
// params, to the idempotency key derived for it; an identical keyless call
// replays that key and gets the same run. kept does the same for a launch
// the server keeps waiting for room, until a call finds it no longer waits
// or its wait is over.
var inflight, kept sync.Map

// errKept is what done is told, as a keptUntil, when the server keeps the
// launch waiting.
var errKept = errors.New("the launch waits for room")

type keptUntil struct{ at time.Time }

func (*keptUntil) Error() string { return errKept.Error() }
func (*keptUntil) Unwrap() error { return errKept }

// waitEnded is whether err is the server's answer for a key whose launch
// waited for room and ended without a session.
func waitEnded(err error) bool {
	var perr *protocol.Error
	return errors.As(err, &perr) && strings.Contains(perr.Message, "waited for room and ended")
}

// keyless gives a launch with no idempotency key one: an identical
// launch's still in flight (dup is true), else a new one, unless guard,
// run under the member's lock, finds a recent identical launch (found is
// true). done ends the in-flight entry when the launch call returns with
// err, or duplicateWindow later when err leaves unknown whether the launch
// happened, so a keyless retry meanwhile replays the key. Told errKept
// with the time the wait ends, done keeps the key until then.
func keyless(member, method string, params any, guard func() (bool, error)) (key string, dup, found bool, done func(error), err error) {
	defer lockLaunches(member)()
	b, err := json.Marshal(params)
	if err != nil {
		return "", false, false, nil, fmt.Errorf("fingerprint launch: %w", err)
	}
	fingerprint := member + "\x00" + method + "\x00" + string(b)
	if k, ok := inflight.Load(fingerprint); ok {
		return k.(string), true, false, func(error) {}, nil
	}
	if k, ok := kept.Load(fingerprint); ok {
		return k.(string), true, false, func(err error) {
			if !errors.Is(err, errKept) && (waitEnded(err) || !uncertain(err)) {
				kept.CompareAndDelete(fingerprint, k)
			}
		}, nil
	}
	if found, err = guard(); err != nil || found {
		return "", false, found, nil, err
	}
	key = uuid.NewString()
	inflight.Store(fingerprint, key)
	return key, false, false, func(err error) {
		forget := func() { inflight.CompareAndDelete(fingerprint, key) }
		var wait *keptUntil
		if errors.As(err, &wait) {
			// Stored before the in-flight entry goes, so a call between the
			// two finds one of them.
			kept.Store(fingerprint, key)
			// The server ends the wait at its next look after that time.
			time.AfterFunc(time.Until(wait.at)+time.Minute, func() { kept.CompareAndDelete(fingerprint, key) })
			forget()
			return
		}
		if uncertain(err) {
			time.AfterFunc(duplicateWindow, forget)
			return
		}
		forget()
	}, nil
}

// launchWait is how long a launch tool waits for the launch call before
// answering with what it started; provisioning can take minutes.
var launchWait = toolTimeout - 10*time.Second

// replayWait bounds the replay that recovers what a launch started.
const replayWait = 5 * time.Second

// launch calls method, a launch whose params carry an idempotency key, on
// a context the tool's deadline and the client's disconnect do not cancel,
// since cancelling it fails the run it is provisioning. Past launchWait it
// replays the key, which the server answers as soon as the run
// exists; finished is false then, err is the replay's, and res is empty if
// that replay failed or is not answered in time either. done runs when the
// launch call returns. A surface with no budget waits for the launch, since
// its member may still be deciding whether to approve it.
func launch[R any](ctx context.Context, c calls, method string, params any, done func(R, error)) (res R, finished bool, err error) {
	act := c.act
	if c.surface.budget() == 0 {
		err = act(ctx, method, params, &res)
		done(res, err)
		return res, true, err
	}
	detached := context.WithoutCancel(ctx)
	first := make(chan error, 1)
	var launched R
	go func() {
		err := act(detached, method, params, &launched)
		done(launched, err)
		first <- err
	}()
	select {
	case err := <-first:
		return launched, true, err
	case <-ctx.Done():
	case <-time.After(launchWait):
	}
	replay := make(chan error, 1)
	var replayed R
	go func() { replay <- act(context.WithValue(detached, replayKey{}, true), method, params, &replayed) }()
	select {
	case err := <-replay:
		if err != nil {
			return res, false, err
		}
		return replayed, false, nil
	case <-time.After(replayWait):
		return res, false, nil
	}
}

// starting answers a launch the replay did not recover, with replayErr
// when the replay failed.
func starting(tool, key string, replayErr error) (string, any, error) {
	text := fmt.Sprintf("The launch is still starting; call %s again with the same arguments and idempotency_key %s to get it.", tool, key)
	out := map[string]any{"state": "starting", "idempotency_key": key, "write": writePending,
		"next": "call " + tool + " again with the same arguments and idempotency_key"}
	if replayErr != nil {
		text += " Looking it up failed: " + replayErr.Error()
		out["error"] = replayErr.Error()
	}
	return text, out, nil
}

// waitingForRoom is the result of a launch the server has no memory or disk
// for and keeps until it has: no session exists yet, and the same call with
// the key says whether it started.
func waitingForRoom(tool, key string, w *protocol.LaunchWaiting) (string, any, error) {
	next := "call " + tool + " again with the same arguments and idempotency_key " + key
	// The refusal can carry text the server did not write, such as git's.
	refusal := strings.Join(strings.Fields(w.Refusal), " ")
	text := fmt.Sprintf("The server has no room for this launch yet, so nothing started. Its refusal: %s. The launch is waiting and starts by itself when there is room; with none by %s it ends. To see whether it started, %s; a call with another key launches a second one. Its owner can cancel it in the dashboard.",
		refusal, w.ExpiresAt, next)
	return text, map[string]any{"state": "waiting", "idempotency_key": key, "write": writePending, "next": next,
		"waiting": map[string]any{"id": w.ID, "state": w.State, "refusal": w.Refusal, "attempts": w.Attempts, "passed": w.Passed, "created_at": w.CreatedAt, "expires_at": w.ExpiresAt}}, nil
}

// recentLaunch is the member's run in the workspace, created within
// duplicateWindow and not stopped, with the same task, agent, mode, model,
// effort, account, fallback policy, extra repositories, child-run setting,
// permission tier, launch prompt policy and Linear issue. A given branch
// matches only a session given the same name at launch; an omitted one only
// a session whose name was not given at launch. An omitted mode, model or
// effort matches any; an omitted account is self, the member's own.
func recentLaunch(ctx context.Context, read Call, in connectorLaunchInput, self string, now time.Time, features []string, prompts string) (protocol.Run, bool, error) {
	choices := slices.Contains(features, protocol.FeatureAutoAllow)
	defaultsSupported := slices.Contains(features, protocol.FeaturePermissionPromptDefaults)
	// A session's current setting cannot tell us whether it started
	// with the same explicit override.
	if in.Prompts != "" {
		return protocol.Run{}, false, nil
	}
	params := struct {
		protocol.RunListParams
		Mine bool `json:"mine"`
	}{protocol.RunListParams{WorkspaceID: in.WorkspaceID}, true}
	var res protocol.RunListResult
	if err := read(ctx, protocol.MethodRunList, params, &res); err != nil {
		return protocol.Run{}, false, err
	}
	linked := linear.FindIssueURL(in.Task)
	if in.LinearIssueURL != "" {
		var err error
		if _, linked, err = linear.ParseIssueURL(in.LinearIssueURL); err != nil {
			return protocol.Run{}, false, nil
		}
	}
	for _, r := range res.Runs {
		var extras []string
		for _, repo := range r.Repos {
			if !repo.Primary {
				extras = append(extras, repo.WorkspaceID)
			}
		}
		if r.TaskBytes == len(in.Task) && strings.HasPrefix(in.Task, r.Task) {
			// A listed session carries only the start of a long task.
			full, err := getRunRecord(ctx, read, r.ID)
			if err != nil {
				return protocol.Run{}, false, err
			}
			r.Task = full.Task
		}
		if r.Harness == in.Harness && r.Task == in.Task && (in.Mode == "" || r.Mode == in.Mode) && (in.Model == "" || r.Model == in.Model || r.RefusedModel == in.Model) && (in.Effort == "" || r.Effort == in.Effort) &&
			cmp.Or(in.AccountMemberID, self) == cmp.Or(r.RequestedAccountMemberID, r.AccountMemberID) &&
			slices.Equal(in.FallbackAccountMemberIDs, r.FallbackAccountMemberIDs) && in.NoFallback == r.NoFallback && in.Children == r.Children && linked == r.LinearIssueURL &&
			(r.BranchSource == string(domain.BranchLaunch)) == (in.Branch != "") && (in.Branch == "" || in.Branch == r.Branch) &&
			cmp.Or(in.Permission, string(domain.PermissionDefault)) == cmp.Or(r.Permission, string(domain.PermissionDefault)) &&
			sameRepos(in.ExtraWorkspaceIDs, extras) && !domain.RunStatus(r.Status).Final() && recent(r.CreatedAt, now) &&
			// A subsession follows the session above it, which a launch from here never does.
			r.ParentRunID == "" &&
			// One whose own choice shows was launched with it, which this launch does not ask for;
			// an Enhanced session's record shows no choice until it runs, so one not yet running may hide one.
			(r.AutoAllow == nil || r.AutoAllow.From != domain.AutoAllowSession) && r.AutoAllowOff != domain.AutoAllowSession &&
			(!choices || !r.ACP || r.Mode == string(domain.LaunchHeadless) || domain.RunStatus(r.Status).Live()) {
			// Even with saved_defaults ignored, the server applies the
			// member's prompt policy. Read it only for a possible match.
			if defaultsSupported && prompts == "" {
				var defaults protocol.LaunchDefaultsResult
				if err := read(ctx, protocol.MethodLaunchDefaultsGet, nil, &defaults); err != nil {
					return protocol.Run{}, false, fmt.Errorf("check prompt policy for a recent launch: %w", err)
				}
				prompts = defaults.PermissionPrompts.State
				if prompts == "" {
					return protocol.Run{}, false, nil
				}
			}
			if defaultsSupported && (r.PromptPolicy == protocol.PermissionPromptsAsk) != (prompts == protocol.PermissionPromptsAsk) {
				continue
			}
			return r, true, nil
		}
	}
	return protocol.Run{}, false, nil
}

func launchRun(ctx context.Context, c calls, in connectorLaunchInput) (string, any, error) {
	// The Assistant's branch passes only on its card, so a blank one is not
	// read as none.
	if c.surface == Assistant && in.Branch != "" && strings.TrimSpace(in.Branch) == "" {
		return "", nil, invalid("branch is blank; leave it out to let the session name its branch")
	}
	in.Branch = strings.TrimSpace(in.Branch)
	switch {
	case in.Template != "":
		return launchTemplate(ctx, c, in)
	case len(in.Params) > 0 || in.TemplateVersion != "":
		return "", nil, invalid("params and template_version are for a template; pass template too")
	case in.Task == "":
		return "", nil, invalid("task is required, or template to run a saved template; aether_launch_options lists the agents and, with workspace_id, the templates")
	}
	info, err := serverInfo(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	book, err := accounts(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	saved, err := savedDefaults(ctx, c.read, in.SavedDefaults)
	if err != nil {
		return "", nil, err
	}
	fill, err := fillSaved(saved, launchSlots{harness: &in.Harness, mode: &in.Mode, model: &in.Model, permission: &in.Permission, account: &in.accountChoice},
		agentLister(ctx, c.read, book), book)
	if err != nil {
		return "", nil, err
	}
	if in.Prompts != "" && !slices.Contains(info.Features, protocol.FeatureAutoAllow) {
		return "", nil, invalid("permission_prompts: server %s has no Always allow and asks every time; its administrator updates it", info.ServerVersion)
	}
	l := links(info.DashboardURL)
	params := protocol.RunLaunchParams{WorkspaceID: in.WorkspaceID, Task: in.Task, Harness: in.Harness, Mode: in.Mode, Model: in.Model, Effort: in.Effort,
		AccountMemberID: in.AccountMemberID, FallbackAccountMemberIDs: in.FallbackAccountMemberIDs, NoFallback: in.NoFallback,
		ExtraWorkspaceIDs: in.ExtraWorkspaceIDs, Children: in.Children, Permission: in.Permission, IdempotencyKey: in.IdempotencyKey,
		LinearIssueURL: in.LinearIssueURL, PermissionPrompts: in.Prompts, Branch: in.Branch}
	// A server that keeps a launch it has no room for is asked to.
	params.Wait = slices.Contains(info.Features, protocol.FeatureLaunchWait)
	dup, done := false, func(error) {}
	if params.IdempotencyKey == "" {
		var prior protocol.Run
		var found bool
		fingerprint := params
		fingerprint.Permission = cmp.Or(params.Permission, string(domain.PermissionDefault))
		params.IdempotencyKey, dup, found, done, err = keyless(info.Member.ID, protocol.MethodRunLaunch, fingerprint, func() (ok bool, err error) {
			prior, ok, err = recentLaunch(ctx, c.read, in, book.self(), time.Now(), info.Features, saved.PermissionPrompts.State)
			return ok, err
		})
		if err != nil {
			return "", nil, err
		}
		if found {
			out := launched(prior, l, book)
			out["duplicate"] = true
			return fmt.Sprintf("You launched this task with %s at %s; returning session %s instead of launching it again. Pass an idempotency_key to launch another.",
				prior.Harness, prior.CreatedAt, prior.ID), out, nil
		}
	}
	res, finished, err := launch(ctx, c, protocol.MethodRunLaunch, withReason(params, in.Reason), func(res protocol.RunLaunchResult, err error) {
		if err == nil && res.Waiting != nil {
			// An unreadable time is the zero time: the key is not kept.
			at, _ := time.Parse(time.RFC3339, res.Waiting.ExpiresAt)
			err = &keptUntil{at: at}
		}
		done(err)
	})
	var ended *protocol.Error
	if waitEnded(err) && errors.As(err, &ended) {
		// The key never launches again, so it is not a retry to offer.
		if in.IdempotencyKey == "" {
			return "", nil, &protocol.Error{Code: ended.Code, Message: ended.Message + "; this call had no key, so the same call again launches anew"}
		}
		return "", nil, err
	}
	if err != nil && finished {
		return "", nil, retryable(savedConflict(err, in.SavedDefaults != savedIgnore, in.IdempotencyKey != ""), params.IdempotencyKey)
	}
	if res.Waiting != nil {
		return waitingForRoom("aether_launch_session", params.IdempotencyKey, res.Waiting)
	}
	if res.Run.ID == "" {
		return starting("aether_launch_session", params.IdempotencyKey, err)
	}
	out := launched(res.Run, l, book)
	receipt := out["launch"].(*launchReceipt)
	receipt.IdempotencyKey, receipt.Skipped = params.IdempotencyKey, res.SkippedFallbackAccounts
	if !dup && !res.Replayed {
		fill.startedOn(res.Run.AccountMemberID)
		fill.stamp(receipt)
	}
	out["idempotency_key"] = params.IdempotencyKey
	switch {
	case dup:
		out["duplicate"] = true
		return fmt.Sprintf("You are already launching this task; returning session %s instead of launching it again. Pass an idempotency_key to launch another.", res.Run.ID), out, nil
	case !finished:
		out["state"], out["write"] = "starting", writePending
		return fmt.Sprintf("Session %s is starting.", res.Run.ID), out, nil
	case res.Replayed:
		out["replayed"] = true
		return fmt.Sprintf("This idempotency_key already launched session %s; nothing new was launched.", res.Run.ID), out, nil
	}
	return fmt.Sprintf("Launched session %s (%s) on %s.", res.Run.ID, res.Run.Status, accountName(receipt)), out, nil
}

// withReason adds the assistant's stated reason to a call's params, for
// the member's confirmation card or its recorded pick; the assistant's
// socket takes it off before the call reaches the server.
func withReason(params any, reason string) any {
	if reason == "" {
		return params
	}
	// params are a method's own params struct, which always encodes as an
	// object.
	b, _ := json.Marshal(params)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(b, &fields)
	fields["reason"], _ = json.Marshal(reason)
	return fields
}

// accountName says whose account a run launched on, and the account it
// asked for when fallback moved it.
func accountName(r *launchReceipt) string {
	name := func(a *accountRef) string {
		switch {
		case a == nil:
			return "an unknown account"
		case a.Access == accessOwn:
			return "your account"
		}
		return cmp.Or(a.Name, a.MemberID) + "'s account"
	}
	if r.RequestedAccount != nil {
		return name(r.Account) + ", as usage fallback moved it from " + name(r.RequestedAccount)
	}
	return name(r.Account)
}

// sentKeys remembers the key of each keyless message by member, run, steer
// and text while it is in flight and for duplicateWindow after.
var sentKeys = struct {
	sync.Mutex
	keys map[string]*sentKey
}{keys: map[string]*sentKey{}}

type sentKey struct {
	key      string
	at       time.Time
	inflight int
	sent     bool
}

// messageKey is the key of a keyless message: an identical message's still
// in flight or from within duplicateWindow, which the server delivers once,
// else a new one. dup is true when an identical message is in flight or was
// sent. done ends the call with whether it succeeded and restarts the
// window, since an assistant call waits for the member's approval first.
func messageKey(member string, p protocol.RunInjectParams, now time.Time) (key string, dup bool, done func(sent, refused bool)) {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%t\x00%s", member, p.RunID, p.Steer, p.Message))
	fingerprint := string(sum[:])
	sentKeys.Lock()
	defer sentKeys.Unlock()
	for f, k := range sentKeys.keys {
		if k.inflight == 0 && now.Sub(k.at) >= duplicateWindow {
			delete(sentKeys.keys, f)
		}
	}
	k, ok := sentKeys.keys[fingerprint]
	if !ok {
		k = &sentKey{key: uuid.NewString()}
		sentKeys.keys[fingerprint] = k
	}
	dup = k.inflight > 0 || k.sent
	k.inflight++
	used := k.key
	return used, dup, func(sent, refused bool) {
		sentKeys.Lock()
		defer sentKeys.Unlock()
		k.inflight--
		k.at = time.Now()
		k.sent = k.sent || sent
		if refused && k.key == used {
			k.key, k.sent = uuid.NewString(), false
		}
	}
}

func messageRun(ctx context.Context, c calls, in connectorMessageInput) (string, any, error) {
	info, err := serverInfo(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	l := links(info.DashboardURL)
	params := protocol.RunInjectParams{RunID: in.RunID, Message: in.Message, Steer: in.Steer, IdempotencyKey: in.IdempotencyKey}
	dup, done := false, func(bool, bool) {}
	if params.IdempotencyKey == "" {
		params.IdempotencyKey, dup, done = messageKey(info.Member.ID, params, time.Now())
	}
	// A refusal, or a cancellation the server gave a reason, lets a keyless
	// repeat through as a new message.
	ended := func(res protocol.RunRoomPostResult, err error) {
		refused := err == nil && (res.Message.State == protocol.RoomMessageNotSent || res.Message.State == protocol.RoomMessageCancelled && res.Message.Failure != nil)
		done(err == nil && !refused, refused)
	}
	var res protocol.RunRoomPostResult
	if c.surface.budget() == 0 {
		err = c.act(ctx, protocol.MethodRunInject, params, &res)
		ended(res, err)
	} else {
		// A call the tool has already answered for must not start a
		// delivery its caller no longer expects.
		if gone := ctx.Err(); gone != nil {
			done(false, false)
			return "", nil, retryable(gone, params.IdempotencyKey)
		}
		d, started := deliver(ctx, c.act, deliveryID(info.Member.ID, in.RunID, params.IdempotencyKey), params, ended)
		if !started {
			// The keyless key stays in use until the delivery it joined ends,
			// and then follows that delivery's outcome.
			go func() {
				<-d.done
				ended(d.res, d.err)
			}()
		}
		wait := time.NewTimer(messageWait)
		defer wait.Stop()
		select {
		case <-d.done:
			res, err = d.res, d.err
		case <-ctx.Done():
			summary, out := acceptedMessage(l, in.RunID, params.IdempotencyKey)
			return summary, out, nil
		case <-wait.C:
			summary, out := acceptedMessage(l, in.RunID, params.IdempotencyKey)
			return summary, out, nil
		}
	}
	m := res.Message
	if err != nil {
		return "", nil, retryable(err, params.IdempotencyKey)
	}
	if kind, taken := keyHolder(m); taken {
		return "", nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"idempotency_key %s belongs to a %s in session %s, so nothing was sent to its agent; send the message with another key", params.IdempotencyKey, kind, in.RunID)}
	}
	if m.State == protocol.RoomMessageNotSent || m.State == protocol.RoomMessageCancelled && m.Failure != nil {
		code, next := "no reason recorded", "aether_get_session shows the session's state; "
		if m.Failure != nil {
			// The result is shared with the calls that joined this delivery.
			f := *m.Failure
			f.Message = clip(f.Message, 1024)
			m.Failure = &f
			code = f.Code
			switch f.Code {
			case "session_protected":
				next = "unprotect it with aether_session_lifecycle; "
			case "unsupported_image":
				next = "drop the images; "
			case "steer_denied":
				next = "ask the session's owner or a workspace admin for access; "
			case "access_revoked":
				next = "aether_get_session shows whether the session still exists; if it does, ask a workspace admin for access; "
			case "control_changed":
				next = ""
			}
		}
		again := "send it again"
		switch {
		case in.IdempotencyKey != "":
			again += " with a new idempotency_key, since " + in.IdempotencyKey + " returns this refusal"
		case m.State == protocol.RoomMessageCancelled:
			again += " with a new idempotency_key"
		}
		said := fmt.Sprintf("message to session %s was not sent (%s; the error is under untrusted.failure); %s%s", in.RunID, code, next, again)
		if !neverReached(m.Failure) {
			said = fmt.Sprintf("whether the message reached session %s is unknown: the server stored it not_sent (%s; the error is under untrusted.failure), a reason "+
				"that does not prove the agent never received it. Sending it again could deliver it twice: tell the user, and send it again only on their word, with a new idempotency_key", in.RunID, code)
		}
		if in.IdempotencyKey == "" {
			said += "; this refusal is stored under idempotency_key " + params.IdempotencyKey + ", which only reads it back"
		}
		return "", nil, &untrustedError{untrusted: map[string]any{"failure": m.Failure}, err: &protocol.Error{Code: protocol.CodeInvalidState, Message: said}}
	}
	out := map[string]any{"run_id": in.RunID, "state": m.State, "outcome": res.Outcome, "url": l.run(in.RunID), "idempotency_key": params.IdempotencyKey, "write": writeOf(m)}
	if m.AgentDelivery != "" {
		out["agent_delivery"] = m.AgentDelivery
	}
	summary := fmt.Sprintf("Message to session %s is %s.", in.RunID, m.State)
	if m.State == protocol.RoomMessageQueued && m.DeliverAfter != nil {
		out["deliver_after"] = *m.DeliverAfter
		summary = fmt.Sprintf("Message to session %s is queued: the member in control can approve or deny it, else it is delivered at %s.", in.RunID, *m.DeliverAfter)
	}
	if dup {
		out["duplicate"] = true
	}
	switch {
	case m.State == protocol.RoomMessageSent && m.AgentDelivery == "queued" && m.AwaitsConversation:
		out["awaits_conversation"] = true
		summary = fmt.Sprintf("Message to session %s is sent and held (agent_delivery queued): the session has no conversation open, since its agent did not restore the last one. "+
			"It reaches the agent once a person chooses Retry or Start a new conversation on the session's page, or runs `cloudfield session conversation %s retry` or `new`; no connector can. "+
			"aether_get_session gives the agent's error. Do not send it again.", in.RunID, in.RunID)
	case m.State == protocol.RoomMessageSent && m.AgentDelivery == "queued" && heldUntil[m.Cause] != "":
		out["cause"] = m.Cause
		summary = fmt.Sprintf("Message to session %s is sent and held (agent_delivery queued): %s. Do not send it again.", in.RunID, heldUntil[m.Cause])
	case m.State == protocol.RoomMessageSent && m.AgentDelivery == "queued" && res.NotDelivered != "":
		out["not_delivered"] = res.NotDelivered
		summary = fmt.Sprintf("Message to session %s is still queued for the agent behind its running turn (agent_delivery queued); it was not delivered into that turn now: %s. It is delivered when the turn ends; do not send it again.", in.RunID, res.NotDelivered)
	case m.State == protocol.RoomMessageSent && m.AgentDelivery == "queued" && in.Steer && res.Outcome == "sent":
		summary = fmt.Sprintf("Message to session %s is sent: the running turn ended as it was steered, so it started a turn of its own; the server has not yet recorded the agent taking it (agent_delivery queued). Do not send it again.", in.RunID)
	case m.State == protocol.RoomMessageSent && m.AgentDelivery == "queued" && in.Steer && res.Outcome == "queued":
		summary = fmt.Sprintf("Message to session %s is sent and queued for the agent (agent_delivery queued): it was not added to a running turn and waits for the agent to take it. Do not send it again.", in.RunID)
	case m.State == protocol.RoomMessageSent && m.AgentDelivery == "queued" && in.Steer:
		summary = fmt.Sprintf("Message to session %s is sent and queued for the agent (agent_delivery queued): this call did not deliver it into a running turn. The agent may already be taking it, or this server cannot deliver a queued message now; aether_get_session with run_id and this idempotency_key says what became of it. Do not send it again.", in.RunID)
	case m.State == protocol.RoomMessageSent && m.AgentDelivery == "queued" && m.BehindTurnSteerable:
		summary = fmt.Sprintf("Message to session %s is sent: handed over and queued for the agent, which the server has not recorded taking it (agent_delivery queued). It waits for the running turn to end; repeating this call with this result's idempotency_key and steer: true delivers it into that turn now.", in.RunID)
	case m.State == protocol.RoomMessageSent && m.AgentDelivery == "queued":
		summary = fmt.Sprintf("Message to session %s is sent: handed over and queued for the agent, which the server has not recorded taking it (agent_delivery queued). It is delivered when the running turn ends, or, while the agent is not running, once it starts again.", in.RunID)
	case m.State == protocol.RoomMessageUncertain && m.AgentDelivery == "delivered":
		summary = fmt.Sprintf("Message to session %s is stored uncertain, but the server recorded its handover to the agent (agent_delivery delivered): do not send it again.", in.RunID)
	case m.State == protocol.RoomMessageUncertain:
		summary = fmt.Sprintf("Message to session %s is uncertain: the server could not confirm that the agent received it. aether_get_session with run_id and this result's idempotency_key says what is known; do not send it again under a new key before reading that.", in.RunID)
	case dup && m.State == protocol.RoomMessageSent:
		summary = fmt.Sprintf("You sent this message to session %s within the last 60s; returning it (%s) instead of sending it again. Send the same text a second time only if the user asks for that, with a new idempotency_key.", in.RunID, m.State)
	case dup:
		// One still queued, or denied or cancelled, is not offered a second time.
		summary = fmt.Sprintf("You sent this message to session %s within the last 60s; returning it (%s) instead of sending it again. aether_get_session with run_id and this result's idempotency_key says what became of it; ask the user before sending the same text again.", in.RunID, m.State)
	}
	return summary, out, nil
}

// acceptedMessage answers a message whose delivery the tool no longer waits
// for: it goes on, at most once, and the read by key says what became of it.
func acceptedMessage(l links, runID, key string) (string, any) {
	next := "aether_get_session with run_id and idempotency_key"
	return fmt.Sprintf("Message to session %s is accepted and still being delivered; the session may be waking. It is delivered at most once. %s %s says what became of it; do not send it again.", runID, next, key),
		map[string]any{"run_id": runID, "state": "accepted", "write": writePending, "idempotency_key": key, "url": l.run(runID), "next": next}
}

// pendingItem is the caller's pending item id of run runID; with late, a
// question that took its default lately, which a late answer still
// reaches, too.
func pendingItem(ctx context.Context, read Call, runID, id string, late bool) (protocol.AttentionItem, error) {
	var res protocol.AttentionListResult
	if err := read(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{}, &res); err != nil {
		return protocol.AttentionItem{}, err
	}
	items := res.Items
	if late {
		items = append(items, res.Defaulted...)
	}
	for _, it := range items {
		if it.RunID == runID && attentionRowOf(it, "", Connector, false).AnswerID == id {
			return it, nil
		}
	}
	return protocol.AttentionItem{}, &protocol.Error{Code: protocol.CodeNotFound,
		Message: fmt.Sprintf("session %s has nothing pending for you with that answer_id; it may be answered already", runID)}
}

// controlHeld adds the way forward to run.input.respond's refusal while
// another member controls the run.
func controlHeld(err error) error {
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeConflict {
		return err
	}
	var data struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(perr.Data, &data) != nil || data.Reason != protocol.ErrorReasonControlHeld {
		return err
	}
	return &protocol.Error{Code: perr.Code, Data: perr.Data,
		Message: perr.Message + "; ask the member in control to answer, or send your answer to the agent with aether_message_session"}
}

func invalid(format string, args ...any) error {
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

func answer(ctx context.Context, c calls, in answerInput) (string, any, error) {
	// With assistant-actions on, the Assistant's late answer runs on a card
	// that says it is late.
	it, err := pendingItem(ctx, c.read, in.RunID, in.AnswerID, c.actions)
	var perr *protocol.Error
	notPending := errors.As(err, &perr) && perr.Code == protocol.CodeNotFound
	if notPending && c.surface == Assistant && c.actions {
		if text, result, ok, rerr := replayAnswer(ctx, c, in); ok || rerr != nil {
			return text, result, rerr
		}
	}
	if notPending && in.IdempotencyKey != "" && in.Answer != "" {
		return answerAgain(ctx, c, in, err)
	}
	if err != nil {
		return "", nil, err
	}
	key := cmp.Or(in.IdempotencyKey, "connector-answer-"+in.AnswerID)
	switch it.Kind {
	case protocol.AttentionKindRoomQuestion:
		if in.Answer == "" {
			return "", nil, invalid("a teammate's question takes answer, the reply text")
		}
		var res protocol.RunRoomPostResult
		if err := c.act(ctx, protocol.MethodRunRoomPost, protocol.RunRoomPostParams{WorkspaceID: it.WorkspaceID, RunID: in.RunID,
			Kind: protocol.RoomMessageReply, Body: in.Answer, CorrelationID: in.AnswerID, IdempotencyKey: key}, &res); err != nil {
			return "", nil, retryable(err, key)
		}
		return fmt.Sprintf("Replied on session %s.", in.RunID), map[string]any{"run_id": in.RunID, "answered": true, "idempotency_key": key}, nil
	case protocol.AttentionKindQuestion:
		if in.OptionID == "" {
			return "", nil, invalid("an agent's question takes option_id, one of the item's options")
		}
		var res protocol.RunInputRespondResult
		if err := c.act(ctx, protocol.MethodRunInputRespond, withReason(protocol.RunInputRespondParams{RunID: in.RunID, RequestID: in.AnswerID,
			OptionID: in.OptionID, Values: in.Values}, in.Reason), &res); err != nil {
			return "", nil, controlHeld(err)
		}
		return fmt.Sprintf("Session %s's question: %s.", in.RunID, res.Status), map[string]any{"run_id": in.RunID, "status": res.Status}, nil
	case protocol.AttentionKindAsk:
		if (in.OptionID == "") == (in.Answer == "") || in.Values != nil {
			return "", nil, invalid("a session's question takes option_id, one of the item's options, or answer, in words")
		}
		// A turn the Assistant started on its own only records its pick on
		// an in-person question; the person still answers it.
		if personOnly(it.Question) && (!c.wake || pinned(it.Question)) {
			return "", nil, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
				"question %s has pictures, a group or the in-person mark, so only a person answers it: under Needs you in the Cloudfield dashboard, or with `cloudfield answer`", in.AnswerID)}
		}
		if in.Version == 0 && pinned(it.Question) && (c.surface != Assistant || c.actions) {
			return "", nil, invalid("question %s has a later version, so aether_answer takes version, the one its aether_needs_attention item lists", in.AnswerID)
		}
		var res protocol.QuestionAnswerResult
		if err := c.act(ctx, protocol.MethodQuestionAnswer, withReason(protocol.QuestionAnswerParams{QuestionID: in.AnswerID, OptionID: in.OptionID, Text: in.Answer,
			Version: in.Version, IdempotencyKey: cmp.Or(in.IdempotencyKey, fmt.Sprintf("connector-answer-%s-v%d", in.AnswerID, in.Version)), RunID: in.RunID}, in.Reason), &res); err != nil {
			return "", nil, controlHeld(err)
		}
		return fmt.Sprintf("Session %s's question %s: %s.", in.RunID, in.AnswerID, res.State), map[string]any{"run_id": in.RunID, "question_id": in.AnswerID, "state": res.State}, nil
	}
	return "", nil, invalid("this item is a %s, which is answered with %s", it.Kind, answerWith(it))
}

// replayAnswer returns the result of the Assistant's first answer to a
// session's question that is no longer pending, which the server returns
// for the same answer and version without answering again, or the
// server's word that its delivery did not surely land; ok is false and
// err nil when it recorded none.
func replayAnswer(ctx context.Context, c calls, in answerInput) (string, any, bool, error) {
	if (in.OptionID == "") == (in.Answer == "") || in.Values != nil {
		return "", nil, false, nil
	}
	var res protocol.QuestionAnswerResult
	err := c.act(ctx, protocol.MethodQuestionAnswer, protocol.QuestionAnswerParams{QuestionID: in.AnswerID, OptionID: in.OptionID, Text: in.Answer,
		Version: in.Version, ReplayOnly: true, RunID: in.RunID}, &res)
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Code == protocol.CodeUnavailable {
		return "", nil, false, err
	}
	if err != nil {
		return "", nil, false, nil
	}
	out := map[string]any{"run_id": in.RunID, "question_id": in.AnswerID, "state": res.State}
	text := fmt.Sprintf("Session %s's question %s: %s.", in.RunID, in.AnswerID, res.State)
	if res.Delivery != "" {
		out["delivery"] = res.Delivery
		text = fmt.Sprintf("Session %s's question %s: %s; the answer has not reached the session yet: it is %s.", in.RunID, in.AnswerID, res.State, res.Delivery)
	}
	return text, out, true, nil
}

// answerAgain repeats a keyed teammate answer whose question is no longer
// pending, so a retry after a lost response gets the saved answer back: the
// server returns what the key already did. It answers only a teammate
// question on the run that the id names or the key already replied to;
// anything else fails with notPending.
func answerAgain(ctx context.Context, c calls, in answerInput, notPending error) (string, any, error) {
	key := in.IdempotencyKey
	r, err := getRunRecord(ctx, c.read, in.RunID)
	if err != nil {
		return "", nil, notPending
	}
	asked, err := roomQuestion(ctx, c.read, r, in.AnswerID, key)
	if err != nil {
		return "", nil, err
	}
	if !asked {
		return "", nil, notPending
	}
	var res protocol.RunRoomPostResult
	if err := c.act(ctx, protocol.MethodRunRoomPost, protocol.RunRoomPostParams{WorkspaceID: r.WorkspaceID, RunID: r.ID,
		Kind: protocol.RoomMessageReply, Body: in.Answer, CorrelationID: in.AnswerID, IdempotencyKey: key}, &res); err != nil {
		return "", nil, retryable(err, key)
	}
	return fmt.Sprintf("Replied on session %s.", r.ID), map[string]any{"run_id": r.ID, "answered": true, "idempotency_key": key}, nil
}

// sameRepos compares two sets of extra workspace ids.
func sameRepos(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// roomPages bounds how many pages of a run's room roomQuestion reads.
const roomPages = 5

// roomQuestion is whether run r's room, newest first, holds question id or a
// reply to it under key.
func roomQuestion(ctx context.Context, read Call, r protocol.Run, id, key string) (bool, error) {
	before := ""
	for range roomPages {
		var page protocol.RoomMessageListResult
		if err := read(ctx, protocol.MethodRunRoomList, protocol.RunRoomListParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Before: before,
			Limit: protocol.CollaborationMaxPageSize}, &page); err != nil {
			return false, err
		}
		if slices.ContainsFunc(page.Messages, func(m protocol.RoomMessage) bool {
			return (m.ID == id && m.Kind == protocol.RoomMessageQuestion) || (m.IdempotencyKey == key && m.CorrelationID == id)
		}) {
			return true, nil
		}
		if page.NextBefore == "" {
			break
		}
		before = page.NextBefore
	}
	return false, nil
}

// acted reports a run action that succeeded with the run's state after
// it; a failure to read that state is part of the result, never a failed
// call, since the action happened.
func acted(ctx context.Context, read Call, l links, id, did string) (string, any, error) {
	r, err := getRunRecord(ctx, read, id)
	if err != nil {
		return fmt.Sprintf("%s session %s; reading its state failed: %v.", did, id, err), map[string]any{"run_id": id, "state_error": err.Error(), "url": l.run(id)}, nil
	}
	paused := ""
	if r.Paused {
		paused = ", paused"
	}
	out := map[string]any{"run_id": r.ID, "state": r.Status, "activity": r.Activity, "paused": r.Paused, "review": r.Review, "url": l.run(r.ID)}
	sandbox := ""
	switch {
	case r.Sandbox == nil:
	case r.Sandbox.State == protocol.SandboxStarting:
		out["sandbox"] = r.Sandbox.State
		sandbox = "; its sandbox is starting, and aether_get_session says when it is up or why it is not"
	case r.Sandbox.State == protocol.SandboxEnding:
		out["sandbox"] = r.Sandbox.State
		sandbox = "; Cloudfield is saving its work and removing its sandbox, and aether_get_session says when that is done"
	case r.Sandbox.State == protocol.SandboxReleasing && r.Sandbox.ReleasedFor == protocol.ReleasedForDisk && did == "Resumed":
		out["sandbox"] = r.Sandbox.State
		sandbox = "; Cloudfield is saving its work and removing its sandbox at its disk limit, and a new one starts once that is done"
	case r.Sandbox.ReleasedFor == protocol.ReleasedForDisk:
		out["sandbox"] = r.Sandbox.State
		sandbox = "; its sandbox reached its disk limit and is removed, so messages wait and none starts until a person resumes it, as aether_resume_session does"
	case r.Sandbox.State == protocol.SandboxReleasing:
		out["sandbox"] = r.Sandbox.State
		sandbox = "; Cloudfield is saving its work and removing its sandbox, and a new one starts once that is done"
	}
	untrusted := map[string]any{}
	said := fmt.Sprintf("%s session %s; it is %s%s%s.", did, r.ID, r.Status, paused, sandbox) + unpublished(r, out, untrusted)
	if len(untrusted) > 0 {
		out["untrusted"] = untrusted
	}
	return said, out, nil
}

func runAction(ctx context.Context, c calls, method, id, did string, params any) (string, any, error) {
	l, err := dashboardLinks(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	if err := c.act(ctx, method, params, &struct{}{}); err != nil {
		return "", nil, err
	}
	return acted(ctx, c.read, l, id, did)
}

func pauseRun(method, did string) func(context.Context, calls, runIDInput) (string, any, error) {
	return func(ctx context.Context, c calls, in runIDInput) (string, any, error) {
		return runAction(ctx, c, method, in.RunID, did, protocol.RunIDParams{RunID: in.RunID})
	}
}

// markReviewed completes only a run whose reported success awaits review:
// run.review complete closes any live run, which is control's to do.
func markReviewed(ctx context.Context, c calls, in reviewInput) (string, any, error) {
	if in.All {
		return markAllReviewed(ctx, c, in)
	}
	if in.Action == protocol.RunReviewComplete {
		r, err := getRunRecord(ctx, c.read, in.RunID)
		if err != nil {
			return "", nil, err
		}
		if r.Review != string(domain.ReviewReady) {
			return "", nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
				"session %s has no reported success awaiting review (review %q); to end it, aether_stop_session, which needs the control scope", r.ID, r.Review)}
		}
		if err := closeWarned(ctx, c.read, in.RunID, string(domain.RunCompleted), "closing", "close", false, in.Acknowledge); err != nil {
			return "", nil, err
		}
	}
	return runAction(ctx, c, protocol.MethodRunReview, in.RunID, "Marked reviewed ("+in.Action+")", protocol.RunReviewParams{RunID: in.RunID, Action: in.Action})
}

// markAllReviewed completes the caller's own sessions in Finished: review
// without close warnings and returns the warned ones, each with run_id the
// shownID of what was shown; acknowledged, it closes the run_ids chosen of
// those, a session that changed since being shown again instead. The
// server checks each again as it closes.
func markAllReviewed(ctx context.Context, c calls, in reviewInput) (string, any, error) {
	switch {
	case in.Action != protocol.RunReviewComplete || in.RunID != "":
		return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "all takes action complete and no run_id"}
	case in.RunIDs != nil && len(in.RunIDs) == 0:
		return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "run_ids is empty: name the warned sessions the user chose, or leave it out to close every session without warnings"}
	case in.Acknowledge && len(in.RunIDs) == 0:
		return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "all with acknowledge closes run_ids, the warned sessions the user chose; none were given"}
	case !in.Acknowledge && len(in.RunIDs) > 0:
		return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "all with run_ids closes the warned sessions the user chose, and needs acknowledge true; without run_ids it closes every session without warnings"}
	}
	var chosen []protocol.ReviewFinishedClose
	for _, id := range in.RunIDs {
		shown, ok := parseShownID(id)
		if !ok {
			return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("run_ids entry %q is not a run_id listed under untrusted.warned", id)}
		}
		chosen = append(chosen, shown)
	}
	var check protocol.RunReviewFinishedResult
	if err := c.act(ctx, protocol.MethodRunReviewFinished, protocol.RunReviewFinishedParams{}, &check); err != nil {
		return "", nil, err
	}
	var closes []protocol.ReviewFinishedClose
	var warned []protocol.RunReviewFinished
	others := 0
	if in.Acknowledge {
		rows := map[string]protocol.RunReviewFinished{}
		for _, row := range check.Runs {
			rows[row.RunID] = row
		}
		for _, shown := range chosen {
			// One not listed now goes to the server, which says why.
			row, ok := rows[shown.RunID]
			if ok && (row.Error != nil || row.StatusSeq != shown.StatusSeq || !slices.Equal(row.Acknowledge, shown.Acknowledge)) {
				warned = append(warned, row)
				continue
			}
			closes = append(closes, shown)
		}
	} else {
		others = check.Others
		for _, row := range check.Runs {
			if row.Error != nil || len(row.Warnings) > 0 {
				warned = append(warned, row)
			} else {
				closes = append(closes, row.Shown(false))
			}
		}
	}
	for i := range warned {
		warned[i].RunID = shownID(warned[i])
	}
	closed, ending, failed := []string{}, []string{}, []protocol.RunReviewFinished{}
	unconfirmed, unattempted := []string{}, []string{}
	var stopped error
	for start := 0; start < len(closes); start += protocol.MaxReviewFinishedRuns {
		batch := closes[start:min(start+protocol.MaxReviewFinishedRuns, len(closes))]
		var res protocol.RunReviewFinishedResult
		if stopped = c.act(ctx, protocol.MethodRunReviewFinished, protocol.RunReviewFinishedParams{Close: batch}, &res); stopped != nil {
			for _, shown := range closes[start:] {
				if len(unconfirmed) < len(batch) {
					unconfirmed = append(unconfirmed, shown.RunID)
				} else {
					unattempted = append(unattempted, shown.RunID)
				}
			}
			break
		}
		for _, row := range res.Runs {
			switch {
			case !row.Closed:
				failed = append(failed, row)
			case row.Ending:
				ending = append(ending, row.RunID)
				fallthrough
			default:
				closed = append(closed, row.RunID)
			}
		}
	}
	said := fmt.Sprintf("Marked %d complete.", len(closed))
	switch n := len(ending); {
	case n == 1:
		said += " 1 is still closing."
	case n > 1:
		said += fmt.Sprintf(" %d are still closing.", n)
	}
	if len(failed) > 0 {
		said += fmt.Sprintf(" %d were not closed; their errors are under untrusted.not_closed.", len(failed))
	}
	if stopped != nil {
		said += fmt.Sprintf(" Closing stopped: %v. Whether the %d under unconfirmed closed is not known; the %d under not_attempted were not tried.", stopped, len(unconfirmed), len(unattempted))
	}
	if len(warned) > 0 {
		said += fmt.Sprintf(" %d have close warnings and were left out, listed under untrusted.warned; show them to the user, then retry with acknowledge true and the run_ids they choose.", len(warned))
	}
	if others > 0 {
		said += fmt.Sprintf(" %d sessions of other members are not included.", others)
	}
	out := map[string]any{"closed": closed, "ending": ending, "others": others,
		"untrusted": map[string]any{"not_closed": failed, "warned": warned}}
	if stopped != nil {
		out["unconfirmed"], out["not_attempted"] = unconfirmed, unattempted
	}
	return said, out, nil
}

// shownID names a warned session as it was shown: its id, status_seq and
// acknowledge, which a retry closes it as.
func shownID(row protocol.RunReviewFinished) string {
	return row.RunID + "@" + strconv.FormatInt(row.StatusSeq, 10) + "@" + strings.Join(row.Acknowledge, "+")
}

func parseShownID(id string) (protocol.ReviewFinishedClose, bool) {
	parts := strings.Split(id, "@")
	if len(parts) != 3 || parts[0] == "" {
		return protocol.ReviewFinishedClose{}, false
	}
	seq, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || seq < 0 {
		return protocol.ReviewFinishedClose{}, false
	}
	shown := protocol.ReviewFinishedClose{RunID: parts[0], StatusSeq: seq}
	if parts[2] != "" {
		shown.Acknowledge = strings.Split(parts[2], "+")
		if slices.Contains(shown.Acknowledge, "") {
			return protocol.ReviewFinishedClose{}, false
		}
	}
	return shown, true
}

// killLoses is what a kill refuses with until it is acknowledged.
const killLoses = "killing session %s ends it abandoned: its work is committed to its branch, its sandbox is removed with the files git ignores and the processes in it, and aether_resume_session reopens it only in a new sandbox. " +
	"aether_pause_session freezes an awake live session instead and frees no memory"

// closeWarned refuses to end run while it has close warnings the caller
// did not acknowledge, naming each one. doing and do name the act, such as
// closing and close. A kill is refused with what it loses even without
// warnings.
func closeWarned(ctx context.Context, read Call, id, outcome, doing, do string, kill, acknowledged bool) error {
	if acknowledged {
		return nil
	}
	// A kill says what it loses also when its warnings could not be read,
	// since the caller may answer that error by acknowledging. A session
	// that is not there or not the caller's, and a call that is malformed,
	// fail as they are.
	unread := func(err error) error {
		perr := &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
		errors.As(err, &perr)
		if !kill || perr.Code == protocol.CodeNotFound || perr.Code == protocol.CodeDenied || perr.Code == protocol.CodeInvalidParams {
			return err
		}
		return &protocol.Error{Code: perr.Code, Data: perr.Data, Message: fmt.Sprintf(killLoses+"; its close warnings could not be read, so nothing was ended: ", id) + perr.Message}
	}
	var res protocol.RunCloseCheckResult
	if err := read(ctx, protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{id}, Outcome: outcome}, &res); err != nil {
		return unread(err)
	}
	if len(res.Runs) != 1 {
		return unread(fmt.Errorf("run.close_check answered for %d sessions, want 1", len(res.Runs)))
	}
	if res.Runs[0].Error != nil {
		return unread(res.Runs[0].Error)
	}
	warnings := res.Runs[0].Warnings
	if len(warnings) == 0 && kill {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			killLoses+"; tell the user, and retry with acknowledge true only if they want it killed, not parked", id)}
	}
	if len(warnings) == 0 {
		return nil
	}
	kinds := make([]string, len(warnings))
	for i, w := range warnings {
		kinds[i] = w.Kind
	}
	lost := ""
	if kill {
		lost = fmt.Sprintf(killLoses+"; ", id)
	}
	return &untrustedError{untrusted: map[string]any{"warnings": warnings}, err: &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
		"%s%s session %s has warnings (%s), listed under untrusted.warnings; show them to the user, then retry with acknowledge true to %s anyway",
		lost, doing, id, strings.Join(slices.Compact(kinds), ", "), do)}}
}

// decidable refuses a request whose text the caller cannot show it was
// given whole, since deciding it by id would decide text nobody saw: a
// short one takes the text word for word, and one the item showed cut takes
// the digest aether_read_request gives with its last part. Neither message
// quotes the agent's text.
func decidable(in decideInput, l links, shown string) error {
	if text := []rune(shown); len(text) > maxText {
		if in.Digest == "" {
			return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
				"session %s's request is longer than aether_needs_attention shows; read all of it to the user with aether_read_request, then decide with the digest its last part gives, or decide it in the Cloudfield dashboard%s", in.RunID, at(l.run(in.RunID)))}
		}
		if in.Action != "" {
			return invalid("a request read in parts is decided by digest alone; leave action out")
		}
		if in.Digest != requestDigest(in.RunID, in.AnswerID, text, len(text)) {
			return invalid("digest is not the one aether_read_request gave with the last part of this request; the request may have changed, so read it again")
		}
		return nil
	}
	if in.Digest != "" {
		return invalid("digest goes with a request aether_read_request gave in parts; this one takes action, its untrusted.text word for word")
	}
	if in.Action != shown {
		return invalid("action is not the pending request's untrusted.text word for word")
	}
	return nil
}

// requestPart is how many runes of a long request aether_read_request
// returns at a time.
const requestPart = 4000

// requestKey keys requestDigest for this process: a digest proves the
// server gave out the text, which knowing the text alone must not. A
// restart makes a reader start over.
var requestKey = func() []byte {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(fmt.Errorf("ops: request digest key: %w", err))
	}
	return key
}()

// requestDigest identifies the first n runes of one pending request's text
// as read so far: the next part is given only for the digest of the parts
// before it, so the last part's digest shows every part was fetched, and it
// fits no other request, no changed text and no text of another length. n leads it, so a reader's
// place is found without hashing every part again.
func requestDigest(runID, answerID string, text []rune, n int) string {
	mac := hmac.New(sha256.New, requestKey)
	mac.Write([]byte(runID + "\x00" + answerID + "\x00" + strconv.Itoa(n) + "\x00" + strconv.Itoa(len(text)) + "\x00" + string(text[:n])))
	return strconv.Itoa(n) + "-" + hex.EncodeToString(mac.Sum(nil)[:16])
}

type readRequestInput struct {
	RunID    string `json:"run_id"`
	AnswerID string `json:"answer_id"`
	After    string `json:"after,omitempty" jsonschema:"the digest of the part before; empty for the first"`
}

// readRequest returns a pending permission request's text a part at a time.
// The assistant reads it with attention.request, which its tool socket
// screens; a connector from attention.list.
func readRequest(ctx context.Context, c calls, in readRequestInput) (string, any, error) {
	it, err := requestItem(ctx, c, in)
	if err != nil {
		return "", nil, err
	}
	if it.Kind != protocol.AttentionKindPermission || it.Request == nil {
		return "", nil, invalid("this item is a %s; aether_read_request reads a permission request", it.Kind)
	}
	if len(it.Request.Options) == 0 {
		return "", nil, invalid("this request is shown and answered in %s", answerWith(it))
	}
	text := []rune(it.Request.Title)
	from := 0
	if in.After != "" {
		n, _, _ := strings.Cut(in.After, "-")
		from, err = strconv.Atoi(n)
		if err != nil || from <= 0 || from >= len(text) || from%requestPart != 0 || in.After != requestDigest(in.RunID, in.AnswerID, text, from) {
			return "", nil, invalid("after is not the digest of an earlier part of this request; start again without it")
		}
	}
	to := min(from+requestPart, len(text))
	out := map[string]any{"run_id": in.RunID, "answer_id": in.AnswerID, "digest": requestDigest(in.RunID, in.AnswerID, text, to),
		"last": to == len(text), "untrusted": map[string]any{"text": string(text[from:to])}}
	if len(text) <= maxText {
		return fmt.Sprintf("All of session %s's request. aether_decide_approval takes its text as action.", in.RunID), out, nil
	}
	if to == len(text) && c.surface == Assistant {
		return fmt.Sprintf("The end of session %s's request. Show the user all of it; they decide it in the Cloudfield dashboard.", in.RunID), out, nil
	}
	if to == len(text) {
		return fmt.Sprintf("The end of session %s's request. Show the user all of it; aether_decide_approval takes this digest.", in.RunID), out, nil
	}
	return fmt.Sprintf("Part of session %s's request, %d of %d characters so far. Call again with after set to this digest.", in.RunID, to, len(text)), out, nil
}

// requestItem is the pending item readRequest reads, as much of it as
// readRequest needs.
func requestItem(ctx context.Context, c calls, in readRequestInput) (protocol.AttentionItem, error) {
	if c.surface != Assistant {
		return pendingItem(ctx, c.read, in.RunID, in.AnswerID, false)
	}
	var res protocol.AttentionRequestResult
	if err := c.read(ctx, protocol.MethodAttentionRequest, protocol.AttentionRequestParams{RunID: in.RunID, AnswerID: in.AnswerID}, &res); err != nil {
		return protocol.AttentionItem{}, err
	}
	return protocol.AttentionItem{RunID: res.RunID, Kind: res.Kind,
		Request: &protocol.AttentionRequest{ID: res.AnswerID, Title: res.Title, Options: make([]protocol.AttentionOption, res.Options)}}, nil
}

func at(url string) string {
	if url == "" {
		return ""
	}
	return " at " + url
}

func decideApproval(ctx context.Context, c calls, in decideInput) (string, any, error) {
	it, err := pendingItem(ctx, c.read, in.RunID, in.AnswerID, false)
	if err != nil {
		return "", nil, err
	}
	l, err := dashboardLinks(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	allow := in.Decision == "allow"
	switch {
	case it.Kind == protocol.AttentionKindPermission && it.Request != nil && len(it.Request.Options) > 0:
		// The assistant may read a long one with aether_read_request, but
		// only the member decides it.
		if c.surface == Assistant && len([]rune(it.Request.Title)) > maxText {
			return "", nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
				"session %s's request is longer than the assistant shows; decide it in the Cloudfield dashboard%s", in.RunID, at(l.run(in.RunID)))}
		}
		if err := decidable(in, l, it.Request.Title); err != nil {
			return "", nil, err
		}
		// allow_always and reject_always would change the agent's policy
		// for later requests, which nobody confirmed.
		want, verb := "reject_once", "Denied"
		if allow {
			want, verb = "allow_once", "Allowed"
		}
		option, offered := "", 0
		for _, o := range it.Request.Options {
			if o.Kind == want {
				option = o.ID
				offered++
			}
		}
		// Allow or deny names a kind: with two options of it, which one is meant is not said.
		if offered > 1 {
			return "", nil, &protocol.Error{Code: protocol.CodeInvalidState,
				Message: fmt.Sprintf("session %s's request offers %d %s options; decide it in the Cloudfield dashboard%s", in.RunID, offered, want, at(l.run(in.RunID)))}
		}
		// The answer is an option's id: one that two options share could be taken for the other.
		if n := len(slices.DeleteFunc(slices.Clone(it.Request.Options), func(o protocol.AttentionOption) bool { return o.ID != option })); option != "" && n != 1 {
			return "", nil, &protocol.Error{Code: protocol.CodeInvalidState,
				Message: fmt.Sprintf("session %s's request has %d options with the id of its %s option, so no answer can tell them apart; the user interrupts the turn and has the agent ask again", in.RunID, n, want)}
		}
		if option == "" {
			return "", nil, &protocol.Error{Code: protocol.CodeInvalidState,
				Message: fmt.Sprintf("session %s's request offers no %s option, and the connector never answers for always; decide it in the Cloudfield dashboard%s", in.RunID, want, at(l.run(in.RunID)))}
		}
		params := protocol.RunInputRespondParams{RunID: in.RunID, RequestID: in.AnswerID, OptionID: option}
		if in.Always {
			if !allow {
				return "", nil, invalid("always goes with allow")
			}
			if strings.HasPrefix(in.AnswerID, domain.SudoRequestPrefix) {
				return "", nil, invalid("always does not apply to a sudo request, which is asked every time")
			}
			info, err := serverInfo(ctx, c.read)
			if err != nil {
				return "", nil, err
			}
			if !slices.Contains(info.Features, protocol.FeatureAutoAllow) {
				return "", nil, invalid("server %s has no Always allow and asks every time; its administrator updates it", info.ServerVersion)
			}
			if !domain.AutoAllowToolKind(it.Request.ToolKind) {
				return "", nil, invalid("always goes with a request to use a tool; a plan or other change of mode is asked every time")
			}
			params.Always = protocol.AlwaysSession
		}
		var res protocol.RunInputRespondResult
		if err := c.act(ctx, protocol.MethodRunInputRespond, withReason(params, in.Reason), &res); err != nil {
			return "", nil, controlHeld(err)
		}
		if res.Status == protocol.RunInputRespondAlreadyAnswered {
			// Someone else's answer won, and it may have been the other one.
			said := fmt.Sprintf("Session %s's request was already answered; this decision changed nothing.", in.RunID)
			if in.Always {
				said += " Whether Always allow is on is in the session's Details in the dashboard: this call did not turn it on, an earlier one may have."
			}
			return said,
				map[string]any{"run_id": in.RunID, "status": res.Status, "url": l.run(in.RunID)}, nil
		}
		said := fmt.Sprintf("%s the request once on session %s: %s.", verb, in.RunID, res.Status)
		if in.Always && res.Status == protocol.RunInputRespondAnswered {
			said += " Cloudfield now allows later requests to use a tool without asking in this session and every subsession under it, replacing a subsession's own choice; sudo requests, plan approvals and questions still ask. The user turns that off in the session's Details in the dashboard, or with cloudfield session set " + in.RunID + " --permission-prompts ask."
		}
		return said, map[string]any{"run_id": in.RunID, "option": want, "status": res.Status, "always": params.Always != "" && res.Status == protocol.RunInputRespondAnswered,
			"url": l.run(in.RunID), "untrusted": map[string]any{"action": clip(it.Request.Title, maxText)}}, nil
	}
	return "", nil, invalid("this item is a %s, which is answered with %s", it.Kind, answerWith(it))
}

// stopRun checks a stop like a close: a kill also ends the run abandoned,
// settling its subsessions and waking its waiters.
func stopRun(ctx context.Context, c calls, in stopInput) (string, any, error) {
	doing, do := "closing", "close"
	if in.Outcome == "" {
		doing, do = "killing", "kill it"
	}
	if err := closeWarned(ctx, c.read, in.RunID, cmp.Or(in.Outcome, string(domain.RunAbandoned)), doing, do, in.Outcome == "", in.Acknowledge); err != nil {
		return "", nil, err
	}
	// The server ends a live session after it answers, so the state read
	// back can still be the old one.
	if in.Outcome == "" {
		return runAction(ctx, c, protocol.MethodRunKill, in.RunID, "Kill accepted for", protocol.RunIDParams{RunID: in.RunID})
	}
	return runAction(ctx, c, protocol.MethodRunClose, in.RunID, "Closed ("+in.Outcome+")", protocol.RunCloseParams{RunID: in.RunID, Outcome: in.Outcome})
}
