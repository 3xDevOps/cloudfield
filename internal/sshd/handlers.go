package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/linear"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// SetTailnetDashboard records, for server.info, the tailnet dashboard's
// base URL while it serves, or why it is not serving.
func (s *Server) SetTailnetDashboard(url string, err error) {
	msg := ""
	if err != nil {
		url, msg = "", err.Error()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tailnetDashboardURL, s.tailnetDashboardErr = url, msg
}

func (s *Server) serverInfo(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	s.mu.Lock()
	dashboardURL, dashboardErr := s.tailnetDashboardURL, s.tailnetDashboardErr
	s.mu.Unlock()
	features := []string{protocol.FeatureMultiRepo, protocol.FeaturePermission, protocol.FeatureWorkspaceAccess, protocol.FeatureLaunchWait, protocol.FeatureAutoAllow, protocol.FeatureAllowForNow, protocol.FeaturePermissionPromptDefaults, protocol.FeatureRememberPermissionPrompts, protocol.FeatureLaunchLimits, protocol.FeatureFileOps, protocol.FeatureFileSearch, protocol.FeatureSubscriptionSwitch, protocol.FeatureLinkMember, protocol.FeatureSandbox, protocol.FeatureDiscard, protocol.FeatureResumeBackground, protocol.FeatureRelease, protocol.FeatureBranchStart, protocol.FeatureAutomaticColor, protocol.FeatureMachines}
	if !s.cfg.Operator.Current().Managed {
		features = append(features, protocol.FeatureMachineManagement)
	}
	if !s.cfg.ScopedSessions {
		features = append(features, protocol.FeatureHarnessSwitch)
	}
	if s.parkControls() != nil {
		features = append(features, protocol.FeatureParkedCheckouts)
	}
	if s.cfg.Services.Approvals != nil {
		features = append(features, protocol.FeatureDraftPreviews)
	}
	if s.cfg.Services.Pictures != nil {
		features = append(features, protocol.FeatureMemberPictures)
	}
	if s.cfg.Services.GitHubOAuth != nil && !s.cfg.ScopedSessions {
		features = append(features, protocol.FeatureGitHubPersonalOAuth)
	}
	// Older clients interpret both generic features as local support.
	if s.cfg.Services.Dictation != nil && s.cfg.Services.Dictation.Installed() {
		features = append(features, protocol.FeatureDictation, protocol.FeatureDictationLive, protocol.FeatureDictationLocal)
	}
	var termsVersion int
	if s.cfg.Services.DictationRelay != nil {
		if _, denied := s.dictationRelayAccount(ctx, member); denied == nil {
			features = append(features, protocol.FeatureDictationDeepgram)
			termsVersion = protocol.DictationTermsVersion
		}
	}
	if s.cfg.Logins != nil && s.cfg.LoginSignIns != nil {
		features = append(features, protocol.FeatureCodexLogins, protocol.FeatureLogins)
	}
	if s.cfg.CarryAnswers {
		features = append(features, protocol.FeatureCarryAnswers)
	}
	if s.cfg.AssistantActions {
		features = append(features, protocol.FeatureAssistantActions)
	}
	if s.cfg.Services.ResourceMap != nil {
		features = append(features, protocol.FeatureResourceMap)
	}
	if s.cfg.AwakeSettings {
		features = append(features, protocol.FeatureAwakeSettings)
	}
	if s.cfg.AssistantMemory {
		features = append(features, protocol.FeatureAssistantMemory)
		if s.cfg.AssistantScreens {
			features = append(features, protocol.FeatureAssistantScreens)
		}
	} else if rules := s.cfg.Services.MemberRules; rules != nil {
		has, err := rules.HasMemberRules(ctx, member)
		if err != nil {
			return nil, rpcError(err)
		}
		if has {
			features = append(features, protocol.FeatureAssistantRules)
		}
	}
	floor := s.minClient()
	return protocol.ServerInfoResult{
		ServerVersion:         s.cfg.release,
		ProtocolVersion:       protocol.Version,
		Time:                  time.Now().UTC().Format(time.RFC3339),
		Member:                protocol.MemberFromDomain(m),
		TailnetHostname:       s.cfg.TailnetHostname,
		TailnetAddr:           s.cfg.TailnetAddr,
		TailnetIdentityAuth:   s.cfg.WhoIs != nil && !s.cfg.NoTailnetSignIn,
		TailnetDashboardError: dashboardErr,
		DashboardURL:          dashboardURL,
		MinClientVersion:      floor.Version,
		Build:                 s.cfg.build,
		Hotfix:                s.cfg.hotfix,
		MinClientBuild:        floor.Build,
		MinClientHotfix:       floor.Hotfix,
		Features:              features,
		DictationTermsVersion: termsVersion,
		StagingGitUnconfined:  s.cfg.StagingGitUnconfined,
		CarryAnswersNote:      s.cfg.CarryAnswersNote,
	}, nil
}

func (s *Server) workspaceList(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	list, err := s.reachableWorkspaces(ctx, actor)
	if err != nil {
		return nil, rpcError(err)
	}
	out := make([]protocol.Workspace, 0, len(list))
	for _, w := range list {
		out = append(out, workspaceWire(actor, w))
	}
	return protocol.WorkspaceListResult{Workspaces: out}, nil
}

func (s *Server) workspaceGet(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.WorkspaceGetParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" {
		return nil, invalidParams("workspace_id is required")
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	if !actor.Reaches(domain.WorkspaceID(p.WorkspaceID)) {
		return nil, rpcError(permissions.ErrNoAccess)
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, domain.WorkspaceID(p.WorkspaceID))
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.WorkspaceGetResult{Workspace: workspaceWire(actor, ws)}, nil
}

func (s *Server) memberList(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	sees, err := s.visibleMembers(ctx, actor)
	if err != nil {
		return nil, rpcError(err)
	}
	list, err := s.cfg.Store.ListMembers(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	out := protocol.MemberListResult{Members: make([]protocol.Member, 0, len(list))}
	for _, m := range list {
		if sees(m.ID) {
			out.Members = append(out.Members, protocol.MemberFromDomain(m))
		}
	}
	if ms, ok := s.cfg.Store.(store.MergeStore); ok {
		merges, err := ms.ListMerges(ctx, "")
		if err != nil {
			return nil, rpcError(err)
		}
		for _, m := range merges {
			if !sees(m.AbsorbedID) && !sees(m.SurvivorID) {
				continue
			}
			if out.MergedInto == nil {
				out.MergedInto = map[string]string{}
			}
			out.MergedInto[string(m.AbsorbedID)] = string(m.SurvivorID)
		}
	}
	return out, nil
}

func (s *Server) runLaunch(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	requested := time.Now()
	p, perr := decodeLaunchParams[protocol.RunLaunchParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" || p.Harness == "" {
		return nil, invalidParams("workspace_id and harness are required")
	}
	if p.PullRequestRepository != "" && p.PullRequest == 0 {
		return nil, invalidParams("pull_request_repository requires pull_request")
	}
	if p.FromBranch != "" || p.PullRequest != 0 || p.FromWorkspace || p.ContinueBranch {
		id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
		switch {
		case fromAssistant(ctx) || id.connector != "":
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "Choose the starting branch or pull request from the dashboard or cloudfield session."}
		case p.CachedBase != "":
			return nil, invalidParams("cached_base cannot override a selected branch or pull request")
		case p.PullRequest != 0:
			if p.PullRequest < 0 || p.FromBranch != "" || p.FromWorkspace || p.ContinueBranch || p.Branch != "" {
				return nil, invalidParams("pull_request must be a positive number and cannot be combined with branch options")
			}
		case p.FromBranch == "":
			return nil, invalidParams("from_branch is required to select a workspace branch or continue an existing branch")
		case p.ContinueBranch && p.Branch != "":
			return nil, invalidParams("choose a new branch name or continue the existing branch, not both")
		}
	}
	if perr = s.launchAdditions(ctx, p); perr != nil {
		return nil, perr
	}
	assistantCard := fromAssistant(ctx) && s.assistantActions()
	if assistantCard {
		if perr = s.assistantLaunchCard(ctx, member, params, p); perr != nil {
			return nil, perr
		}
	}
	mode := domain.LaunchMode(p.Mode)
	if mode != "" && !mode.Valid() {
		return nil, invalidParams("invalid mode: " + p.Mode)
	}
	if err := domain.ValidModel(p.Model); err != nil {
		return nil, invalidParams(err.Error())
	}
	if err := domain.ValidEffort(p.Effort); err != nil {
		return nil, invalidParams(err.Error())
	}
	// A taskless launch opens the agent's TUI with no prompt; headless has no
	// interactive surface, so it still needs a task.
	if p.Task == "" && mode == domain.LaunchHeadless {
		return nil, invalidParams("task is required in headless mode")
	}
	if err := ValidateExtraWorkspaces(p.WorkspaceID, p.ExtraWorkspaceIDs); err != nil {
		return nil, invalidParams(err.Error())
	}
	if p.Harness == "codex" && domain.LoginID(p.Login).Added() {
		if !signInsInPerson(ctx) || p.AccountMemberID != "" && p.AccountMemberID != string(member) {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "only the owner can select a named Codex login"}
		}
		if p.Permission == string(domain.PermissionIsolated) {
			return nil, invalidParams("named Codex logins do not support Isolated sessions")
		}
	}
	policy, err := fallback.Policy(p.FallbackAccountMemberIDs, p.NoFallback)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	if p.Children != "" && p.Children != domain.ChildrenOn && p.Children != domain.ChildrenOff {
		return nil, invalidParams(`children must be "on", "off" or empty`)
	}
	permission, err := domain.ParsePermission(p.Permission)
	if err != nil {
		return nil, invalidParams(protocol.MethodRunLaunch + ": " + err.Error())
	}
	prompts := domain.PermissionPrompts(p.PermissionPrompts)
	if !prompts.Valid() {
		return nil, invalidParams(fmt.Sprintf("permission_prompts must be %q, %q or empty", domain.PermissionPromptsAsk, domain.PermissionPromptsAllow))
	}
	if expected := p.ExpectedPermissionPrompts; expected != "" {
		if prompts != "" || expected != "auto" && !domain.PermissionPrompts(expected).Valid() {
			return nil, invalidParams(`expected_permission_prompts must be "ask", "allow" or "auto" and requires omitting permission_prompts`)
		}
	}
	if note, ok := ctx.Value(auditNoteKey{}).(*auditNote); ok && (prompts != "" || p.RememberPermissionPrompts) {
		note.always = true
	}
	if p.RememberPermissionPrompts {
		id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
		if p.Client != protocol.ClientDashboard || id.connector != "" || fromAssistant(ctx) {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "run.launch: only the dashboard can remember permission prompts"}
		}
	}
	// A launch that waited for room is tried again with the client its
	// first try recorded here.
	switch {
	case prompts == "" && !p.RememberPermissionPrompts || assistantCard:
		p.Client = ""
	case attemptOf(ctx) == nil:
		if p.Client, perr = autoAllowClient(ctx, protocol.MethodRunLaunch, p.Client); perr != nil {
			return nil, perr
		}
	}
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); ok && id.connector != "" && prompts == domain.PermissionPromptsAllow {
		if perr = scopeRefusal(id, protocol.MethodRunLaunch+" with permission_prompts allow", scopeControl); perr != nil {
			return nil, perr
		}
	}
	// An omitted tier and "default" are one launch to its idempotency key;
	// servers before this fingerprinted "default" as given.
	explicitDefault := p.Permission == string(domain.PermissionDefault)
	if permission == domain.PermissionDefault {
		p.Permission = ""
	}
	if p.Limits != nil {
		if err := scheduler.ValidateRunBudgets(p.Limits.CPUs, p.Limits.MemoryBytes, p.Limits.Pids); err != nil {
			return nil, invalidParams(err.Error())
		}
	}
	// The idempotency fingerprint covers the link as the client sent it, so
	// a receipt recorded before links existed still matches its retry.
	linkedIssue := linear.FindIssueURL(p.Task)
	if p.LinearIssueURL != "" {
		_, canonical, err := linear.ParseIssueURL(p.LinearIssueURL)
		if err != nil {
			return nil, invalidParams(err.Error())
		}
		linkedIssue = canonical
	}
	key := p.IdempotencyKey
	p.IdempotencyKey = ""
	// Whether a launch may wait is not part of what it launches: a retry
	// with or without it is the same request.
	// The assistant's launches do not wait: nothing of what asked for one,
	// a connector or a device behind an assistant turn, would be there to
	// check again when it starts.
	wait := p.Wait && !fromAssistant(ctx)
	p.Wait = false
	attempt := attemptOf(ctx)
	// A waiting launch's try is in person only as its stored request says.
	if _, person := s.PersonPresent(ctx); person && attempt == nil {
		ctx = domain.WithInPerson(ctx)
	}
	var earlier any
	if explicitDefault {
		given := p
		given.Permission = string(domain.PermissionDefault)
		earlier = given
	}
	// Cancelling a launch mid-provisioning fails the run it is creating, so
	// it outlives the caller's channel; a server shutdown still stops it.
	// A launch still waiting for admission has created nothing, and waits
	// only as long as its caller.
	caller := ctx
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(s.authCtx(), cancel)()
	// A member merge by a server that did not move the receipt with it
	// brought a launch's key without the receipt that held its request, so
	// no receipt refuses another request under it. This does, before that
	// request reserves the key for itself. A started launch keeps no
	// request to compare, so any request under its key is refused.
	if attempt == nil && key != "" {
		if prior, err := s.cfg.Store.LaunchIntentByKey(ctx, member, key); err == nil {
			switch {
			case prior.State.Open() && !sameRequest(prior.Params, p):
				return nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s: idempotency_key %q is the key of a launch with other params that is waiting for room; use a new key for a new launch", protocol.MethodRunLaunch, key)}
			case prior.State == domain.IntentStarted:
				if _, _, rerr := s.cfg.Store.LaunchReceipt(ctx, member, key); errors.Is(rerr, store.ErrNotFound) {
					return nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s: idempotency_key %q is the key of a launch that waited for room and started as session %s, and its request is no longer kept to compare with this one; use a new key for a new launch", protocol.MethodRunLaunch, key, prior.ID)}
				}
			}
		}
	}
	var childrenErr *protocol.Error
	var waiting *domain.LaunchIntent
	run, replayed, perr := s.idempotentLaunch(ctx, member, key, protocol.MethodRunLaunch, p, earlier, func(created func(domain.RunID)) (*domain.Run, *protocol.Error) {
		// The key of a launch that waits answers with that launch, or with
		// how it ended, and never launches a second one.
		if attempt == nil && key != "" {
			prior, err := s.cfg.Store.LaunchIntentByKey(ctx, member, key)
			switch {
			case errors.Is(err, store.ErrNotFound):
			case err != nil:
				return nil, rpcError(err)
			case prior.State.Open() && !wait:
				// A caller that did not ask to wait gets no result it may
				// not know: the refusal, as a launch always answered.
				return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf("%s: %s; the launch under idempotency_key %q is waiting for room and starts by itself",
					protocol.MethodRunLaunch, prior.Refusal, key)}
			case prior.State.Open():
				waiting = prior
				return nil, nil
			case prior.State == domain.IntentStarted:
				started, getErr := s.reachableRun(ctx, member, prior.ID)
				if getErr != nil {
					return nil, rpcError(getErr)
				}
				return started, nil
			default:
				return nil, endedLaunchError(prior)
			}
		}
		granted, err := s.grantedLimits(ctx, member, attempt, p.Limits)
		if err != nil {
			return nil, rpcError(err)
		}
		launched := p
		launched.LinearIssueURL = linkedIssue
		launched.Limits = &protocol.RunLimits{CPUs: granted.CPUs, MemoryBytes: granted.MemoryBytes, Pids: granted.Pids}
		var refused error
		var selected *domain.LaunchBase
		if attempt != nil {
			selected = &attempt.intent.Base
		} else if p.FromBranch != "" || p.PullRequest != 0 {
			base, startErr := s.selectedStart(ctx, member, p)
			if startErr != nil {
				return nil, startErr
			}
			selected = &base
		}
		try := func(queue bool) (*domain.Run, *protocol.Error) {
			return s.launchRun(ctx, caller, member, launched, mode, policy, selected, attempt, queue, &refused, func(id domain.RunID) {
				if created != nil {
					created(id)
				}
				if attempt != nil {
					close(attempt.created)
				}
				// Recorded with the row, before the agent starts, so the agent
				// never runs under the member setting the launcher overrode.
				if p.Children != "" {
					childrenErr = s.setRunChildren(ctx, member, id, p.Children)
				}
			})
		}
		started, launchErr := try(wait)
		if attempt != nil {
			attempt.refused = refused
		}
		if launchErr != nil && wait && attempt == nil && scheduler.IsCapacityRefusal(refused) {
			in, untried, waitErr := s.waitForRoom(ctx, member, key, p, granted, refused, selected, requested)
			if waitErr != nil {
				return nil, waitErr
			}
			if in != nil {
				waiting = in
				return nil, nil
			}
			// Past a limit on waiting, and never tried: it is launched as it
			// would have been without asking to wait, and a refusal for
			// room says why it does not wait.
			refused = nil
			started, launchErr = try(false)
			if launchErr != nil && scheduler.IsCapacityRefusal(refused) {
				launchErr = &protocol.Error{Code: launchErr.Code, Data: launchErr.Data, Message: launchErr.Message + "; " + untried}
			}
			return started, launchErr
		}
		return started, launchErr
	})
	if perr != nil {
		return nil, perr
	}
	if waiting != nil {
		res := protocol.RunLaunchResult{Waiting: wireWaiting(waiting, s.awakeSettings(ctx).Wait())}
		if waiting.Limits != nil {
			res.Limits, res.LimitsAsked = limitsReceipt(*waiting.Limits, p.Limits)
		}
		return res, nil
	}
	// A run whose child-run choice was not recorded must not go on under the
	// member setting it overrode, and must not survive to be launched again
	// by a retry of this failed call.
	if childrenErr != nil {
		if killErr := s.cfg.Runs.Kill(context.WithoutCancel(ctx), run.ID, member); killErr != nil {
			return nil, &protocol.Error{Code: childrenErr.Code, Message: fmt.Sprintf("%s; stopping session %s also failed: %v", childrenErr.Message, run.ID, killErr)}
		}
		return nil, &protocol.Error{Code: childrenErr.Code, Message: fmt.Sprintf("%s; session %s was stopped, so launch again", childrenErr.Message, run.ID)}
	}
	if p.RememberPermissionPrompts && !replayed {
		if attempt != nil {
			requested = time.Unix(0, attempt.promptsRequestedAt)
		}
		// This launch released admission before provisioning. A new pick
		// must not land between another launch's prompt read and its row.
		saveErr := s.authorizationMu.LockContext(ctx)
		if saveErr == nil {
			saveErr = s.cfg.Store.SetLaunchPrompts(ctx, member, prompts, requested)
			s.authorizationMu.Unlock()
		}
		if saveErr != nil {
			return nil, rpcError(fmt.Errorf("run.launch: session %s started but its permission prompts were not saved for future launches: %w", run.ID, saveErr))
		}
	}
	res := protocol.RunLaunchResult{Run: s.runSnapshot(ctx, member, run), Replayed: replayed}
	res.Limits, res.LimitsAsked = limitsReceipt(run.Limits, p.Limits)
	return res, nil
}

// launchRun admits and starts p as member. attempt is the waiting launch it
// starts, if any; queue sends it behind the launches already waiting; and
// refused receives the launch's own error when the scheduler refuses it.
func (s *Server) launchRun(ctx, caller context.Context, member domain.MemberID, p protocol.RunLaunchParams, mode domain.LaunchMode, policy domain.AccountFallback,
	selected *domain.LaunchBase, attempt *launchAttempt, queue bool, refused *error, created func(domain.RunID)) (*domain.Run, *protocol.Error) {
	ctx = runtime.WithSteps(ctx)
	workspaces := append([]domain.WorkspaceID{domain.WorkspaceID(p.WorkspaceID)}, workspaceIDs(p.ExtraWorkspaceIDs)...)
	authorize := func() (LaunchAdmission, *protocol.Error) {
		admission, err := AuthorizeLaunch(ctx, s.cfg.Store, member, p.AccountMemberID, workspaces)
		if errors.Is(err, permissions.ErrDenied) {
			return admission, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunLaunch + ": " + err.Error()}
		}
		if err != nil {
			return admission, rpcError(err)
		}
		return admission, nil
	}
	// Admitted before anything of the workspace or the account's logins is
	// read, and again under the mutex below.
	if _, perr := authorize(); perr != nil {
		return nil, perr
	}
	permission := cmp.Or(domain.Permission(p.Permission), domain.PermissionDefault)
	login, perr := s.launchLogin(ctx, domain.WorkspaceID(p.WorkspaceID), member, domain.MemberID(p.AccountMemberID), p.Harness, p.Login, mode, permission)
	if perr != nil {
		return nil, perr
	}
	payer := sync.OnceValues(func() (string, error) {
		return s.cfg.Runs.LoginPayer(ctx, domain.WorkspaceID(p.WorkspaceID), member, p.Harness, mode)
	})
	check := func() error {
		if login.Added() {
			if paidBy, err := payer(); err != nil || paidBy != "" {
				return cmp.Or(err, scheduler.EnvironmentPays(login, paidBy))
			}
		}
		account := domain.Account{Member: member, Login: login}
		if p.Harness == "claude" && p.Model != "" && p.Login != "" {
			if unknown, err := s.cfg.Runs.LoginUsageUnknown(ctx, member, account, p.Harness); err != nil || unknown {
				return err
			}
		}
		asked := fallback.ModelLaunch{Model: p.Model, Payer: payer}
		return asked.Check(ctx, s.cfg.Services.Usage, member, account, p.Harness)
	}
	var warming sync.WaitGroup
	// A waiting launch starts from the base it kept.
	if mirrors := s.cfg.Services.Mirrors; mirrors != nil && p.CachedBase == "" && selected == nil {
		// The launch's own base capture reports a refresh that fails.
		warming.Go(func() { _ = mirrors.Warm(ctx, domain.WorkspaceID(p.WorkspaceID)) })
	}
	err := check()
	warming.Wait()
	if err != nil {
		return nil, rpcError(err)
	}
	if err = s.authorizationMu.LockContext(caller); err != nil {
		return nil, rpcError(fmt.Errorf("%s: the request ended before the session was admitted, so no session was started: %w", protocol.MethodRunLaunch, err))
	}
	unlockAuthorization := sync.OnceFunc(s.authorizationMu.Unlock)
	defer unlockAuthorization()
	if attempt != nil {
		switch err = attempt.recheck(ctx); {
		case errors.Is(err, errUnverified):
			return nil, &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
		case err != nil:
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: err.Error()}
		}
	}
	admission, perr := authorize()
	if perr != nil {
		return nil, perr
	}
	// An unnamed start is chosen again under the mutex: the login chosen
	// before the usage read may have been turned off or removed meanwhile.
	if p.Login == "" {
		again, perr := s.launchLogin(ctx, domain.WorkspaceID(p.WorkspaceID), member, domain.MemberID(p.AccountMemberID), p.Harness, p.Login, mode, permission)
		if perr != nil {
			return nil, perr
		}
		if again != login {
			login = again
			if err = check(); err != nil {
				return nil, rpcError(err)
			}
		}
	}
	account := admission.Account.ID
	if mode == "" {
		if mode, err = s.cfg.Runs.DefaultMode(ctx, member, account, p.Harness); err != nil {
			return nil, rpcError(err)
		}
	}
	var limits domain.RunLimits
	if p.Limits != nil {
		limits = domain.RunLimits{CPUs: p.Limits.CPUs, MemoryBytes: p.Limits.MemoryBytes, Pids: p.Limits.Pids}
	}
	opts := domain.LaunchOptions{
		Limits:     limits,
		CachedBase: p.CachedBase, Model: p.Model, Effort: p.Effort, Permission: permission, PermissionPrompts: domain.PermissionPrompts(p.PermissionPrompts), PermissionPromptsClient: p.Client, RequestedAccount: account, AccountLogin: login, Fallback: policy,
		NamedLogin: p.Login != "" && signInsInPerson(ctx),
		LoginOwner: attempt == nil && member == account && signInsInPerson(ctx),
		Admitted:   unlockAuthorization, Created: created, Queue: queue, Base: selected,
		ExtraWorkspaces: workspaceIDs(p.ExtraWorkspaceIDs), LinearIssueURL: p.LinearIssueURL, Branch: p.Branch, Machine: p.MachineID,
	}
	if !p.RememberPermissionPrompts && opts.PermissionPrompts == "" {
		if err = ApplyLaunchPrompts(ctx, s.cfg.Store, member, &opts); err != nil {
			return nil, rpcError(err)
		}
	}
	if p.ExpectedPermissionPrompts != "" {
		current := string(opts.PermissionPrompts)
		if current == "" {
			setting, readErr := s.cfg.Store.MemberAutoAllow(ctx, member)
			if readErr != nil {
				return nil, rpcError(readErr)
			}
			current = "auto"
			if setting.SetBy != "" {
				current = permissionPromptsState(setting)
			}
		}
		if current != p.ExpectedPermissionPrompts {
			return nil, &protocol.Error{Code: protocol.CodeConflict, Message: "run.launch: permission prompts changed. Review the choice in New session and launch again.", Data: json.RawMessage(`{"reason":"permission_prompts_changed"}`)}
		}
	}
	if attempt != nil {
		in := attempt.intent
		opts.ReservedRunID, opts.Intent, opts.Retry, opts.Reclaim, opts.Queue, opts.CachedBase = in.ID, true, true, attempt.reclaim, false, ""
		opts.AskedAt = in.CreatedAt
	}
	run, err := launchWithOptions(ctx, s.cfg.Runs, domain.WorkspaceID(p.WorkspaceID), member, account, p.Task, p.Harness, mode, opts)
	if err != nil {
		*refused = err
		if errors.Is(err, errLaunchOptionsUnsupported) {
			if p.Harness == "codex" && login.Added() {
				return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "this server cannot launch on a named Codex login. Update the server or start a new session on the default login"}
			}
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.launch: launch options (a cached base, a model or an effort) are not supported by this server"}
		}
		return nil, rpcError(err)
	}
	return run, nil
}

func (s *Server) runGet(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := runIDParams(params)
	if perr != nil {
		return nil, perr
	}
	run, err := s.reachableRun(ctx, member, p)
	if err != nil {
		return nil, rpcError(err)
	}
	prs, err := s.cfg.Store.RunPullRequests(ctx, run.ID)
	if err != nil {
		return nil, rpcError(err)
	}
	snap := []protocol.Run{s.runSnapshot(ctx, member, run)}
	if err := s.fillWaitConditions(ctx, member, []*domain.Run{run}, snap); err != nil {
		return nil, rpcError(err)
	}
	out := protocol.RunResult{Run: snap[0]}
	out.Run.LastInterruption = s.lastInterruption(ctx, member, run)
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	for _, pr := range prs {
		title, _ := reads.Text(ctx, run.ID, pr.Title)
		out.PullRequests = append(out.PullRequests, protocol.RecordedPullRequest{Repo: string(pr.RepoWorkspace), Repository: pr.Repository,
			Number: pr.Number, URL: pr.URL, State: pr.State, Title: title, HeadBranch: reads.Head(ctx, run, pr.HeadBranch), BaseBranch: reads.PRBase(ctx, run, pr.BaseBranch),
			Draft: pr.Draft != nil && *pr.Draft, MergedAt: pr.MergedAt, CheckedAt: pr.ObservedAt})
	}
	return out, nil
}

// runMachine is the joined machine a session runs on, as every member who
// sees the session sees it.
func (s *Server) runMachine(ctx context.Context, run *domain.Run) *protocol.RunMachine {
	id := run.ChosenMachine
	link := s.links().State(id)
	out := &protocol.RunMachine{ID: string(id), State: protocol.RunMachineUnreachable, Since: timePtr(link.Since)}
	switch {
	case link.Link != protocol.HostLinkConnected:
	case s.cfg.MachineReached != nil && !s.cfg.MachineReached(ctx, id):
		// It is online, and the link its sessions are served on is not.
		out.Since = nil
	default:
		out.State = protocol.RunMachineConnected
	}
	if h, err := s.cfg.Store.GetHost(ctx, id); err == nil {
		out.Name = h.Name
		if gone := cmp.Or(h.RemovedAt, h.LostAt); gone != nil {
			out.State, out.Since = protocol.RunMachineLost, gone
		} else if out.Since == nil && out.State == protocol.RunMachineUnreachable {
			// This server has not heard from it since it started.
			out.Since = h.LastSeenAt
		}
	}
	if s.cfg.LastSave != nil {
		out.SavedAt, out.SaveError = s.cfg.LastSave(ctx, run)
	}
	return out
}

// runSnapshot decorates every run response, including mutation results, as
// member reads it. A protection or launch response must not erase input
// learned from the stream.
func (s *Server) runSnapshot(ctx context.Context, member domain.MemberID, run *domain.Run) protocol.Run {
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	shown := *run
	reads.Hold(ctx, &shown)
	out := protocol.RunFromDomain(&shown)
	if len(run.Extras) > 0 {
		name := string(run.WorkspaceID)
		if ws, err := s.cfg.Store.GetWorkspace(context.Background(), run.WorkspaceID); err == nil {
			name = ws.Name
		}
		out.Repos = protocol.RunRepos(run, name)
	}
	reads.WireRun(ctx, &out)
	if s.cfg.CarryAnswersOn != nil && s.cfg.CarryAnswersOn(ctx) {
		out.Carry = s.cfg.Carry.Reads(carry.Viewer{Member: member}).WireCarry(ctx, run)
		if out.Carry != nil {
			out.Carry.Locked, out.Carry.NoDevice = s.carryLocked(ctx, member, run), !signedInDevice(ctx)
		}
	} else {
		out.Carry = s.cfg.Carry.Reads(carry.Viewer{Member: member}).WireStillCarried(ctx, run)
	}
	out.AutoAllow, out.AutoAllowOff, out.AutoAllowLostBy, out.AllowForNow = s.runAutoAllow(context.Background(), run)
	if run.AccountLogin.Added() {
		logins, err := s.cfg.Store.ListAgentLogins(context.Background(), run.AccountMember(), run.Harness)
		if err == nil {
			if l, perr := addedLogin(logins, string(run.AccountLogin)); perr == nil {
				out.AccountLoginName = l.Name
			}
		}
	}
	if run.ChosenMachine != "" {
		out.Machine = s.runMachine(ctx, run)
		// Nothing here knows what an agent does on a machine out of reach.
		if out.Machine.State != protocol.RunMachineConnected && slices.Contains([]domain.RunActivity{
			domain.ActivityWorking, domain.ActivityWaitingTools, domain.ActivityWaitingAgents, domain.ActivityWaitingCI,
		}, domain.RunActivity(out.Activity)) {
			out.Activity = string(domain.ActivityDisconnected)
		}
	}
	out.ResumeWaiting = s.resumeWaitsFor(run.ID)
	if s.cfg.Runs != nil {
		out.Paused = s.cfg.Runs.Paused(run.ID)
		sandbox := s.cfg.Runs.Sandbox(run.ID)
		out.Sandbox = &sandbox
		sleep := s.cfg.Runs.Sleep(run.ID)
		out.ConversationError, out.ConversationResumable = sleep.ConversationError, sleep.ConversationResumable
		if sleep.AsleepSince != nil {
			since := sleep.AsleepSince.UTC().Format(time.RFC3339Nano)
			out.AsleepSince, out.AsleepSaved, out.AsleepInMemory, out.Waking, out.WakeError = &since, sleep.Saved, sleep.InMemory, sleep.Waking, sleep.WakeError
			if sleep.WakingSince != nil {
				waking := sleep.WakingSince.UTC().Format(time.RFC3339Nano)
				out.WakingSince = &waking
			}
			if sleep.WakeErrorSince != nil {
				failing := sleep.WakeErrorSince.UTC().Format(time.RFC3339Nano)
				out.WakeErrorSince = &failing
			}
		}
		opened := s.cfg.Runs.InputOpened(run.ID)
		out.Cause = string(s.cfg.Runs.Cause(run.ID, run.Activity))
		// The row may be older than the scheduler's answer.
		if strings.HasPrefix(run.Reason, domain.WaitBrokenReasonPrefix) || strings.HasPrefix(run.Reason, domain.BehindTurnReasonPrefix) {
			out.Stalled = string(s.cfg.Runs.Stalled(run.ID, run.Activity))
		}
		out.Warning = s.cfg.Runs.Warning(run.ID, run.Activity)
		out.Wait = s.cfg.Runs.Wait(run.ID, run.Activity)
		if l, ok := s.cfg.Runs.Liveness(run.ID); ok {
			out.Liveness = protocol.RunLivenessFromDomain(l)
		}
		out.TurnStartedAt = s.currentTurn(run.ID)
		pending := s.cfg.Runs.PendingInputs(run.ID)
		out.PendingInputs = reads.Inputs(ctx, run.ID, pending)
		// Only a request this record lists counts, and none while the
		// session is paused, which needs nobody. A Background run has no
		// terminal to answer a question in, so only its permission
		// requests wait on a person.
		var oldest time.Time
		for _, request := range pending {
			at, ok := opened[request]
			if ok && !out.Paused && (request.Kind == "permission" || run.Mode != domain.LaunchHeadless) && (oldest.IsZero() || at.Before(oldest)) {
				oldest = at
			}
		}
		if !oldest.IsZero() {
			since := oldest.UTC().Format(time.RFC3339Nano)
			out.NeedsYouSince = &since
		}
		out.Switching = string(s.cfg.Runs.Switching(run.ID))
		out.PublishRefusals = s.cfg.Runs.PublishRefusals(context.Background(), run)
	}
	if run.Status.Live() {
		out.CheckoutRefused = s.checkoutRefused(context.Background(), run.ID)
	}
	reads.WireRefusals(ctx, &out)
	if s.cfg.Control != nil {
		if holder, ok := s.cfg.Control.Status(string(run.ID)); ok {
			out.ControllerMemberID = string(holder.MemberID)
		}
		out.LastControllerMemberID = string(s.cfg.Control.LastHolder(string(run.ID)))
	}
	return out
}

func runIDParams(params json.RawMessage) (domain.RunID, *protocol.Error) {
	p, perr := decodeParams[protocol.RunIDParams](params)
	if perr != nil {
		return "", perr
	}
	if p.RunID == "" {
		return "", invalidParams("run_id is required")
	}
	return domain.RunID(p.RunID), nil
}

func (s *Server) runKill(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return s.runAct(ctx, member, params, s.cfg.Runs.Kill)
}

func (s *Server) runRelease(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	if fromAssistant(ctx) {
		return s.assistantRelease(ctx, member, params)
	}
	return s.runAct(ctx, member, params, s.cfg.Runs.Release)
}

func (s *Server) runDelete(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	return s.runAct(ctx, member, params, s.cfg.Runs.DeleteRun)
}

// runArchive hides a finished run from the board, or restores it. The guard
// checked Kill, matching run.delete's gate.
func (s *Server) runArchive(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunArchiveParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	if p.Archived {
		if perr := s.archiveHolds(ctx, member, domain.RunID(p.RunID)); perr != nil {
			return nil, perr
		}
	}
	run, err := s.cfg.Runs.SetArchived(ctx, domain.RunID(p.RunID), member, p.Archived)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, run)}, nil
}

// runSeen records that the caller opened a run. The guard resolves the run
// (View); the scheduler clears outcome_unseen only for the run's owner.
func (s *Server) runSeen(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunSeenParams](params)
	if perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Runs.Seen(ctx, domain.RunID(p.RunID), member)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, run)}, nil
}

// runPause pauses a session, and ends the wait of a resume of it: a pause
// of a session that is paused already and whose resume waited only does
// that.
func (s *Server) runPause(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunPauseParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	run := domain.RunID(p.RunID)
	waited, err := s.stopResume(ctx, run)
	if err != nil {
		return nil, rpcError(err)
	}
	// A stop of the wait alone never pauses, so one sent after the
	// session resumed leaves it at work.
	if p.StopWaiting {
		return struct{}{}, nil
	}
	err = s.cfg.Runs.Pause(ctx, run, member)
	// The pause of a session that cannot be paused again, as it is paused
	// or ended, was the stop of its resume that waited.
	if waited && err != nil {
		if row, rerr := s.cfg.Store.GetRun(ctx, run); s.cfg.Runs.Paused(run) || rerr == nil && row.Status.Terminal() {
			return struct{}{}, nil
		}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return struct{}{}, nil
}

const (
	agentStartTheirs      = "the shell in its agent's terminal is theirs to end"
	newConversationTheirs = "its conversation is theirs to end"
)

// admitAgentStart refuses method while another member controls a Standard
// session whose agent is not running: the start ends the login shell its
// terminal runs, which may be theirs. It refuses before the session is
// woken, by the session's record, which can be behind its terminal: the
// scheduler checks again where it starts the agent.
func (s *Server) admitAgentStart(ctx context.Context, member domain.MemberID, run domain.RunID, method string) *protocol.Error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return rpcError(err)
	}
	if r.Mode != domain.LaunchTUI || s.cfg.Runs.Sleep(run).ConversationError == "" {
		return nil
	}
	return s.admitWithoutLease(ctx, member, run, method, agentStartTheirs, func() error { return nil })
}

// agentStartError is err of a start of run's agent, with the scheduler's
// refusal for another member's control worded as admitAgentStart's.
func (s *Server) agentStartError(ctx context.Context, err error, run domain.RunID, method string) *protocol.Error {
	var held *scheduler.ControlHeldError
	if errors.As(err, &held) {
		theirs := agentStartTheirs
		if r, getErr := s.cfg.Store.GetRun(ctx, run); getErr == nil && r.Mode == domain.LaunchACP {
			theirs = newConversationTheirs
		}
		return s.controlRefusal(ctx, &controlHeldError{holder: held.Holder}, method, run, theirs)
	}
	return rpcError(err)
}

// serverRefusal reports whether err, of a start of a session's agent, is one
// of the scheduler's typed refusals that hold the server's own words alone.
// The one that names the program in the session's terminal is left out, and
// so is ErrNoLiveEnvironment, which can hold why a sandbox did not start.
func serverRefusal(err error) bool {
	var held *scheduler.ControlHeldError
	return errors.As(err, &held) || scheduler.IsCapacityRefusal(err) ||
		errors.Is(err, errInvalidTransition) && !strings.HasSuffix(err.Error(), domain.TerminalProgramRuns) ||
		errors.Is(err, scheduler.ErrSwitching) || errors.Is(err, scheduler.ErrMoving) ||
		errors.Is(err, scheduler.ErrSignedOut) || errors.Is(err, scheduler.ErrNoAddedLogins) || errors.Is(err, scheduler.ErrEnvironmentPays)
}

func (s *Server) runConversation(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunConversationParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	if p.Action != protocol.RunConversationRetry && p.Action != protocol.RunConversationNew {
		return nil, invalidParams(`action must be "retry" or "new"`)
	}
	if perr = s.admitAgentStart(ctx, member, domain.RunID(p.RunID), protocol.MethodRunConversation); perr != nil {
		return nil, perr
	}
	run := domain.RunID(p.RunID)
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	// Asked before the open, while the store holds the session; reads keeps it.
	line := reads.Line(ctx, run)
	restored, err := s.cfg.Runs.OpenConversation(ctx, run, member, p.Action == protocol.RunConversationNew)
	if err != nil {
		perr = s.agentStartError(ctx, err, run, protocol.MethodRunConversation)
		if line == "" {
			// The tree can be carried while the conversation opens.
			reads = s.cfg.Carry.Reads(carryViewer(ctx, member))
			line = reads.Line(ctx, run)
		}
		lead := errInvalidTransition.Error() + ": " + domain.ConversationFromDisk
		why, fromDisk := strings.CutPrefix(perr.Message, lead)
		if line == "" || !fromDisk && serverRefusal(err) {
			return nil, perr
		}
		if !fromDisk {
			lead = ""
		}
		return nil, &protocol.Error{Code: perr.Code, Message: lead + reads.ConversationError(ctx, run, why)}
	}
	opened := protocol.RunConversationNew
	if restored {
		opened = protocol.RunConversationRestored
	}
	return protocol.RunConversationResult{Opened: opened}, nil
}

func (s *Server) runAct(ctx context.Context, member domain.MemberID, params json.RawMessage, act func(context.Context, domain.RunID, domain.MemberID) error) (any, *protocol.Error) {
	id, perr := runIDParams(params)
	if perr != nil {
		return nil, perr
	}
	if err := act(ctx, id, member); err != nil {
		return nil, rpcError(err)
	}
	return struct{}{}, nil
}

func (s *Server) runInject(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	rooms, perr := s.rooms()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunInjectParams](params)
	if perr != nil {
		return nil, perr
	}
	if perr = assistantLease(ctx, protocol.MethodRunInject, protocol.ACPLease{ControlSessionID: p.ControlSessionID, ControlGeneration: p.ControlGeneration}); perr != nil {
		return nil, perr
	}
	if perr = refuseAgentMentions(ctx, member, protocol.MethodRunInject, p.Mentions); perr != nil {
		return nil, perr
	}
	ctx = messageVia(ctx)
	out, run, posted, perr := s.inject(ctx, rooms, member, p)
	if perr != nil {
		return nil, perr
	}
	if out.Receipt == string(collab.ReceiptSent) {
		// The message can have been delivered after its caller left.
		if perr = s.promptAnswersInput(context.WithoutCancel(ctx), run, posted); perr != nil {
			return nil, perr
		}
	}
	return out, nil
}

// inject posts p as run.inject does, and returns the run it reached and
// when the post was stored, before its delivery.
func (s *Server) inject(ctx context.Context, rooms RoomService, member domain.MemberID, p protocol.RunInjectParams) (protocol.RunRoomPostResult, *domain.Run, time.Time, *protocol.Error) {
	if p.RunID == "" || (p.Message == "" && len(p.Attachments) == 0) || p.IdempotencyKey == "" {
		return protocol.RunRoomPostResult{}, nil, time.Time{}, invalidParams("run_id, message or attachments, and idempotency_key are required")
	}
	if len(p.IdempotencyKey) > protocol.CollaborationMaxIdempotencyKeyBytes {
		return protocol.RunRoomPostResult{}, nil, time.Time{}, invalidParams("idempotency_key is too long")
	}
	if perr := validateCollaborationAttachments(p.Attachments); perr != nil {
		return protocol.RunRoomPostResult{}, nil, time.Time{}, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return protocol.RunRoomPostResult{}, nil, time.Time{}, rpcError(err)
	}
	if run.Status.Terminal() {
		return protocol.RunRoomPostResult{}, nil, time.Time{}, endedRefusal(protocol.MethodRunInject, run.ID)
	}
	// Woken before the room's delivery admission, which a wake must not hold.
	// A Standard session whose agent is not running holds the message as
	// it is, asleep too. A session with no sandbox holds it for the agent
	// its next sandbox starts, which is built once the message is stored.
	// A repeat of a stored post wakes nothing; the room's insert guard
	// still decides which post is stored. One that mentions someone is
	// stored, and they are told, before the room has the session woken.
	stored := false
	if lookup, ok := s.cfg.Store.(interface {
		GetRoomMessageByIdempotency(context.Context, domain.MemberID, domain.RunID, string) (*store.RoomMessage, error)
	}); ok {
		_, err = lookup.GetRoomMessageByIdempotency(ctx, member, run.ID, p.IdempotencyKey)
		stored = err == nil
	}
	sleep := s.cfg.Runs.Sleep(run.ID)
	wakes := !stored && (run.Mode != domain.LaunchTUI || sleep.ConversationError == "")
	built := !s.noSandbox(run.ID)
	var wake func(context.Context) error
	if wakes && built {
		wake = func(ctx context.Context) error { return s.cfg.Runs.WakeRun(ctx, run.ID, member) }
		if len(p.Mentions) == 0 || sleep.AsleepSince == nil && !sleep.Changing {
			if err = wake(ctx); err != nil {
				return protocol.RunRoomPostResult{}, nil, time.Time{}, rpcError(err)
			}
			wake = nil
		}
	}
	result, err := rooms.Post(ctx, collab.MessageInput{
		WorkspaceID:    run.WorkspaceID,
		RunID:          run.ID,
		ActorID:        member,
		Kind:           store.RoomMessageSteerRequest,
		Body:           p.Message,
		Mentions:       p.Mentions,
		Attachments:    p.Attachments,
		IdempotencyKey: p.IdempotencyKey,
		Steer:          p.Steer,
		Wake:           wake,

		ControllerSessionID:  p.ControlSessionID,
		ControllerGeneration: p.ControlGeneration,
	})
	if err != nil {
		return protocol.RunRoomPostResult{}, nil, time.Time{}, collaborationRPCError(err)
	}
	if wakes && !built {
		// Why no build starts is on the session's sandbox, where the
		// sender reads it; the message is stored either way.
		s.startSandbox(run.ID, member)
	}
	out := roomMutationResult(result)
	marked := []protocol.RoomMessage{out.Message}
	s.markBehindTurn(ctx, marked, time.Now())
	out.Message = marked[0]
	var posted time.Time
	if result.Message != nil {
		posted = result.Message.CreatedAt
	}
	return out, run, posted, nil
}

func (s *Server) runClose(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunCloseParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	outcome := domain.RunStatus(p.Outcome)
	if outcome != domain.RunMerged && outcome != domain.RunAbandoned {
		return nil, invalidParams(`outcome must be "merged" or "abandoned"`)
	}
	id := domain.RunID(p.RunID)
	if err := s.cfg.Runs.CloseRun(ctx, id, member, outcome); err != nil {
		return nil, rpcError(err)
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, run)}, nil
}

func (s *Server) runReview(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunReviewParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	switch p.Action {
	case protocol.RunReviewComplete, protocol.RunReviewLater, protocol.RunReviewNotYet:
	default:
		return nil, invalidParams(`action must be "complete", "later" or "not-yet"`)
	}
	reportedOnly := p.Action == protocol.RunReviewComplete && (fromAssistant(ctx) || connectorReviewReportedOnly(ctx))
	run, err := s.cfg.Runs.Review(ctx, domain.RunID(p.RunID), member, p.Action, reportedOnly)
	if errors.Is(err, scheduler.ErrReviewNotReported) && fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s complete: session %s has no reported success awaiting review; the Assistant marks only a reported success reviewed", protocol.MethodRunReview, p.RunID)}
	}
	if errors.Is(err, scheduler.ErrReviewNotReported) {
		id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
		return nil, scopeRefusal(id, protocol.MethodRunReview+" complete of a session with no reported success awaiting review", scopeControl)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, run)}, nil
}

func (s *Server) runHandoff(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunHandoffParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" || p.ToMemberID == "" {
		return nil, invalidParams("run_id and to_member_id are required")
	}
	to := domain.MemberID(p.ToMemberID)
	// A subsession beside its session leaves that session's VM first, with
	// none of this handler's locks held: the move takes lifecycle locks,
	// which a change of account holds while it waits for authorizationMu.
	// Every check is made again once it has left.
	s.authorizationMu.Lock()
	run, perr := s.handoffAdmitted(ctx, member, p)
	s.authorizationMu.Unlock()
	if perr != nil {
		return nil, perr
	}
	if to != run.MemberID {
		if err := s.cfg.Runs.MoveHelperOut(ctx, run.ID); err != nil {
			code := protocol.CodeDenied
			if errors.Is(err, scheduler.ErrHelperMoving) {
				code = protocol.CodeUnavailable
			}
			return nil, &protocol.Error{Code: code, Message: protocol.MethodRunHandoff + ": " + err.Error()}
		}
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if run, perr = s.handoffAdmitted(ctx, member, p); perr != nil {
		return nil, perr
	}
	from := run.MemberID
	outbox, ok := s.cfg.Store.(store.HandoffOutboxStore)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.handoff: durable handoff outbox is not configured"}
	}
	operationID := fmt.Sprintf("handoff-%s-%d-%d", run.ID, time.Now().UTC().UnixNano(), s.handoffSeq.Add(1))
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// The order is authorizationMu, then the run's control, then a single
	// try of its ownership. A launch holds that from reading the owner
	// until its first delivery of the context pack, waits for it before
	// any other lock, and takes neither of these while it holds it: the
	// handoff never lands between the two, and never waits.
	transfer := func() error {
		release, held := s.cfg.Runs.TryHoldOwnership(run.ID)
		if !held {
			return errFirstDelivery
		}
		defer release()
		if slots, ok := s.cfg.Store.(store.HelperSlotStore); ok {
			if shares, err := slots.SharesVM(commitCtx, run.ID); err != nil {
				return err
			} else if shares {
				return store.ErrSharedVM
			}
		}
		// The new owner's agent never reads the previous owner's pack: it
		// leaves the session's files before ownership moves.
		if err := s.cfg.Runs.RevokeHandedOffPack(commitCtx, run.ID); err != nil {
			return fmt.Errorf("take the context pack out of the session's files: %w", err)
		}
		return outbox.TransferRunWithHandoff(commitCtx, &store.HandoffOutbox{
			ID: operationID, WorkspaceID: run.WorkspaceID, RunID: run.ID,
			ActorID: member, FromMemberID: from, ToMemberID: to,
			EvidenceState:    store.HandoffEvidencePending,
			PublicationState: store.HandoffPublicationPending,
		})
	}
	if s.cfg.Control != nil {
		displaced, transferErr := s.cfg.Control.AdmitRevoke(p.RunID, control.RevocationRevoked, transfer)
		if transferErr != nil {
			return nil, handoffError(transferErr)
		}
		if displaced != nil {
			s.cancelControlAttach(p.RunID, displaced.SessionID, displaced.Generation, errAttachControlRevoked)
		}
	} else if err := transfer(); err != nil {
		return nil, handoffError(err)
	}
	// The ownership commit is the handoff's durable linearization point.
	// Every post-transfer side effect is an outbox phase and may safely be
	// retried after this handler or the whole server exits.
	s.recordHandoffContext(commitCtx, operationID, run, member, from, to, outbox)
	return struct{}{}, nil
}

// handoffAdmitted returns the session p names once member may hand it to
// the member p names, as both read now. The caller holds authorizationMu.
func (s *Server) handoffAdmitted(ctx context.Context, member domain.MemberID, p protocol.RunHandoffParams) (*domain.Run, *protocol.Error) {
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	if cerr := permissions.Check(permissions.Handoff, actor, target); cerr != nil {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunHandoff + ": " + cerr.Error()}
	}

	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	// Handing a run to a member without Launch (a viewer or one awaiting
	// approval) orphans it: only an admin could then steer or kill it.
	to := domain.MemberID(p.ToMemberID)
	recipient, err := s.visibleMember(ctx, member, to)
	if err != nil {
		return nil, rpcError(err)
	}
	if recipient.Pending {
		return nil, invalidParams(fmt.Sprintf("cannot hand off to %s: their membership is pending, never admitted", recipient.DisplayName))
	}
	recipientActor := permissions.ActorOf(recipient)
	if derr := permissions.Check(permissions.Launch, recipientActor, permissions.Target{}); derr != nil {
		return nil, invalidParams(fmt.Sprintf("cannot hand off to %s: viewers cannot own sessions", recipient.DisplayName))
	}
	if derr := checkLaunchIn(recipientActor, runWorkspaces(run)); derr != nil {
		return nil, invalidParams(fmt.Sprintf("cannot hand off to %s: they have no access to every workspace of this session", recipient.DisplayName))
	}
	if !s.superAdmin(ctx, to) {
		saved, lerr := s.cfg.Store.ServerRunLimits(ctx)
		if lerr != nil {
			return nil, rpcError(fmt.Errorf("%s: read the server's session limits: %w", protocol.MethodRunHandoff, lerr))
		}
		server := s.sessionBoot().Resolve(s.cfg.RunLimits, saved, domain.RunLimits{})
		if run.Limits.CPUs > server.CPUs || run.Limits.MemoryBytes > server.MemoryBytes || run.Limits.Pids > server.Pids {
			sessionText, serverText := limitsTexts(run.Limits, server)
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: cannot hand off to %s: the session's limits (%s) are above the server's (%s); only a super admin can take it",
				protocol.MethodRunHandoff, recipient.DisplayName, sessionText, serverText)}
		}
	}
	return run, nil
}

const handoffReplayInterval = 5 * time.Second

// errFirstDelivery refuses a handoff while a launch gives the session's
// agent its first context; nothing has changed.
var errFirstDelivery = errors.New("the session is still giving its first context; hand it off again in a moment")

func handoffError(err error) *protocol.Error {
	if errors.Is(err, errFirstDelivery) {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: errFirstDelivery.Error()}
	}
	if errors.Is(err, store.ErrSharedVM) {
		return &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunHandoff + ": the session shares its VM with a subsession, so it cannot change owner; hand it off after the subsession has ended, or cancel the subsession first"}
	}
	return rpcError(err)
}

func (s *Server) recordHandoffContext(ctx context.Context, operationID string, run *domain.Run, actor, from, to domain.MemberID, outbox store.HandoffOutboxStore) {
	if run == nil {
		return
	}
	h, err := outbox.GetHandoffOutbox(ctx, operationID)
	if err != nil {
		slog.Warn("sshd: load handoff outbox after transfer", "operation", operationID, "error", err)
		return
	}
	if h.WorkspaceID == "" {
		h.WorkspaceID = run.WorkspaceID
	}
	if h.RunID == "" {
		h.RunID = run.ID
	}
	if h.ActorID == "" {
		h.ActorID = actor
	}
	if h.FromMemberID == "" {
		h.FromMemberID = from
	}
	if h.ToMemberID == "" {
		h.ToMemberID = to
	}
	s.processHandoffOutbox(ctx, h, outbox, s.cfg.Services.Rooms, handoffEvidenceCapture(s.cfg.Services.Evidence))
}

func handoffEvidenceCapture(v EvidenceService) EvidenceCaptureService {
	capture, _ := v.(EvidenceCaptureService)
	return capture
}

func (s *Server) replayHandoffOutbox(ctx context.Context, outbox store.HandoffOutboxStore, rooms RoomService, evidenceCapture EvidenceCaptureService) {
	ticker := time.NewTicker(handoffReplayInterval)
	defer ticker.Stop()
	for {
		s.replayPendingHandoffs(ctx, outbox, rooms, evidenceCapture)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) replayPendingHandoffs(ctx context.Context, outbox store.HandoffOutboxStore, rooms RoomService, evidenceCapture EvidenceCaptureService) {
	if pager, ok := outbox.(store.HandoffOutboxPager); ok {
		before := ""
		for {
			pending, next, err := pager.ListPendingHandoffOutboxPage(ctx, before, store.MaxCollaborationPageSize)
			if err != nil {
				slog.Warn("sshd: list pending handoffs", "error", err)
				return
			}
			for _, h := range pending {
				if h == nil {
					continue
				}
				s.processHandoffOutbox(ctx, h, outbox, rooms, evidenceCapture)
			}
			if next == "" || next == before {
				return
			}
			before = next
		}
	}
	pending, err := outbox.ListPendingHandoffOutbox(ctx, store.MaxCollaborationPageSize)
	if err != nil {
		slog.Warn("sshd: list pending handoffs", "error", err)
		return
	}
	for _, h := range pending {
		if h == nil {
			continue
		}
		s.processHandoffOutbox(ctx, h, outbox, rooms, evidenceCapture)
	}
}

func (s *Server) processHandoffOutbox(ctx context.Context, h *store.HandoffOutbox, outbox store.HandoffOutboxStore, rooms RoomService, evidenceCapture EvidenceCaptureService) {
	if h == nil {
		return
	}
	if h.TimelineState == store.HandoffTimelinePending {
		if _, err := s.cfg.Bus.Publish(ctx, events.Event{
			ID: "handoff:" + h.ID + ":timeline", Time: h.CreatedAt,
			WorkspaceID: h.WorkspaceID, RunID: h.RunID, ActorID: h.ActorID,
			Payload: events.TimelinePayload{Kind: events.TimelineHandoff, Message: string(h.ToMemberID)},
		}); err != nil {
			slog.Warn("sshd: publish handoff timeline", "operation", h.ID, "error", err)
			return
		}
		if err := outbox.MarkHandoffTimeline(ctx, h.ID); err != nil {
			slog.Warn("sshd: mark handoff timeline", "operation", h.ID, "error", err)
			return
		}
		h.TimelineState = store.HandoffTimelinePublished
	}
	if h.CoauthorState == store.HandoffCoauthorPending {
		if err := s.cfg.Runs.RecordHandoffOperation(ctx, h.RunID, h.FromMemberID, h.ID, h.CreatedAt); err != nil {
			slog.Warn("sshd: apply handoff co-author", "operation", h.ID, "error", err)
			return
		}
		if err := outbox.MarkHandoffCoauthor(ctx, h.ID); err != nil {
			slog.Warn("sshd: mark handoff co-author", "operation", h.ID, "error", err)
			return
		}
		h.CoauthorState = store.HandoffCoauthorPublished
	}
	if h.EvidenceState == store.HandoffEvidencePending {
		state, packetID, complete := captureHandoffEvidence(ctx, h, evidenceCapture)
		if !complete {
			return
		}
		if err := outbox.SetHandoffEvidence(ctx, h.ID, packetID, state); err != nil {
			slog.Warn("sshd: persist handoff evidence state", "operation", h.ID, "error", err)
			return
		}
		h.EvidenceState, h.EvidencePacketID = state, packetID
	}
	if h.PublicationState == store.HandoffPublicationPending {
		if rooms == nil {
			slog.Warn("sshd: handoff room service unavailable", "operation", h.ID)
			return
		}
		evidenceContext := "evidence unavailable"
		if h.EvidenceState == store.HandoffEvidenceAvailable && h.EvidencePacketID != "" {
			evidenceContext = "evidence packet " + h.EvidencePacketID
		}
		body := fmt.Sprintf("handoff id=%s actor=%s outgoing=%s incoming=%s; %s",
			h.ID, h.ActorID, h.FromMemberID, h.ToMemberID, evidenceContext)
		if _, err := rooms.Post(ctx, collab.MessageInput{
			WorkspaceID: h.WorkspaceID, RunID: h.RunID, ActorID: h.ActorID,
			Kind: store.RoomMessageSystem, Body: body, IdempotencyKey: h.ID,
		}); err != nil {
			slog.Warn("sshd: publish handoff room record", "operation", h.ID, "error", err)
			return
		}
		if err := outbox.MarkHandoffPublished(ctx, h.ID, h.CreatedAt); err != nil {
			slog.Warn("sshd: mark handoff publication", "operation", h.ID, "error", err)
			return
		}
	}
}

func captureHandoffEvidence(ctx context.Context, h *store.HandoffOutbox, capture EvidenceCaptureService) (state, packetID string, complete bool) {
	if capture == nil {
		return store.HandoffEvidenceUnavailable, "", true
	}
	packet, err := capture.Capture(ctx, evidence.Request{
		RunID: h.RunID, CreatorID: h.ActorID, Trigger: store.EvidenceHandoff,
		IdempotencyKey: h.ID,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) ||
			errors.Is(err, gitengine.ErrCheckoutNotFound) ||
			errors.Is(err, gitengine.ErrRunMetadataNotFound) {
			return store.HandoffEvidenceUnavailable, "", true
		}
		// A transport, staging, or database error is operational. Keep the
		// pending state so the bounded replay worker can retry it.
		slog.Warn("sshd: handoff evidence capture pending", "operation", h.ID, "error", err)
		return "", "", false
	}
	if packet.ID == "" {
		slog.Warn("sshd: handoff evidence capture returned no packet", "operation", h.ID)
		return "", "", false
	}
	return store.HandoffEvidenceAvailable, packet.ID, true
}

func (s *Server) runPull(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunPullParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	run, err := s.reachableRun(ctx, member, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	if refusal := s.transcriptRefusal(ctx, member, run.ID); refusal != nil {
		return nil, refusal
	}
	var workspace domain.WorkspaceID
	var branch string
	if p.Repo != "" && domain.WorkspaceID(p.Repo) != run.WorkspaceID {
		extra, ok := run.ExtraRepo(domain.WorkspaceID(p.Repo))
		if !ok {
			return nil, invalidParams("repo " + p.Repo + " is not one of the session's repos")
		}
		workspace, branch = extra.WorkspaceID, extra.Branch
	} else {
		// The member's copy keeps the name, so the session's agent may no
		// longer change it; the name is read after that.
		if err = s.cfg.Runs.FinalizeBranch(ctx, run.ID); err != nil {
			return nil, rpcError(err)
		}
		if run, err = s.reachableRun(ctx, member, run.ID); err != nil {
			return nil, rpcError(err)
		}
		workspace, branch = run.WorkspaceID, run.Branch
	}
	return protocol.RunPullResult{
		Repo:        p.Repo,
		WorkspaceID: string(workspace),
		RepoPath:    "/" + string(workspace) + ".git",
		Branch:      branch,
	}, nil
}

// ValidateExtraWorkspaces checks the extra_workspace_ids of a run launch.
func ValidateExtraWorkspaces(primary string, extras []string) error {
	seen := map[string]bool{primary: true}
	for _, id := range extras {
		switch {
		case id == "":
			return errors.New("extra_workspace_ids must not contain an empty id")
		case id == primary:
			return fmt.Errorf("extra workspace %s is the primary workspace", id)
		case seen[id]:
			return fmt.Errorf("extra workspace %s is listed twice", id)
		}
		seen[id] = true
	}
	return nil
}

func workspaceIDs(ids []string) []domain.WorkspaceID {
	out := make([]domain.WorkspaceID, len(ids))
	for i, id := range ids {
		out[i] = domain.WorkspaceID(id)
	}
	return out
}
