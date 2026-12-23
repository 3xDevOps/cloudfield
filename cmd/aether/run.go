package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

func init() {
	register(command{
		name:  "session",
		short: "launch an agent session",
		usage: "cloudfield session <task> [flags]\n" +
			"cloudfield session - [flags]\n" +
			"cloudfield session --template <name> [--param <name=value>]... [--workspace <name>]\n" +
			"cloudfield session switch <session-id> --mode standard|enhanced\n" +
			"cloudfield session set <session-id> [--model <model>] [--effort <level>] [--permission-prompts allow|ask|follow]\n" +
			"cloudfield session conversation <session-id> retry|new\n" +
			"cloudfield session lift [--undo] <session-id>   (every session of its tree)",
		example: "cloudfield session \"fix the flaky login test\" --agent claude\n" +
			"cloudfield session \"review this dependency upgrade\" --agent claude --permission isolated\n" +
			"cloudfield session - --agent codex --idempotency-key fix-login-1 < task.md\n" +
			"cloudfield session --template nightly-audit\n" +
			"cloudfield session switch run-d6ay38tj8j --mode enhanced\n" +
			"cloudfield session set run-d6ay38tj8j --model opus --effort high\n" +
			"cloudfield session \"fix the flaky login test\" --agent claude --permission-prompts allow\n" +
			"cloudfield session set run-d6ay38tj8j --permission-prompts ask\n" +
			"cloudfield session \"fix the login redirect\" --agent claude --branch fix/login-redirect\n" +
			"cloudfield session \"backport the fix\" --agent claude --from release --branch fix/backport\n" +
			"cloudfield session \"finish the migration\" --agent codex --continue-branch migration\n" +
			"cloudfield session \"build the kernel\" --agent claude --machine big-1\n" +
			"cloudfield session \"address review comments\" --agent codex --pr 42\n" +
			"cloudfield session conversation run-d6ay38tj8j retry\n" +
			"cloudfield session lift run-d6ay38tj8j",
		flags: true,
		run:   runRun,
	})
}

func runRun(args []string) error {
	if len(args) > 1 && args[0] == "lift" && (args[1] == "--undo" || !strings.HasPrefix(args[1], "-")) {
		return runLift(args[1:])
	}
	if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		switch args[0] {
		case "switch":
			return runSwitch(args[1:])
		case "set":
			return runSet(args[1:])
		case "conversation":
			return runConversation(args[1:])
		}
	}
	fs := newFlagSet("session")
	agent := fs.String("agent", "", "agent name")
	mode := fs.String("mode", "", launchModeHelp+" (default: "+defaultModeHelp+")")
	model := fs.String("model", "", modelHelp)
	effort := fs.String("effort", "", effortHelp)
	prompts := fs.String("permission-prompts", "", "ask leaves tool requests sent to Cloudfield for you. allow approves eligible ones once each. Built-in agents keep their own permission bypass either way. By default, Cloudfield approves eligible Enhanced and Background ACP requests on any account, including shared accounts. Standard leaves terminal prompts unchanged. Attached subsessions can inherit the choice. It also applies if you switch to Enhanced. Excludes sudo, plans and questions.")
	permission := fs.String("permission", "", "root, default or isolated: root lets sudo run without asking, default asks you before each sudo, isolated keeps every change outside the checkout to the session (default: default)")
	workspace := fs.String("workspace", "", "workspace ID or name (default: the only workspace)")
	account := fs.String("account", "", "member ID whose shared agent account to use")
	login := fs.String("login", "", "use your own login by name or id for this new session. Codex uses your default unless you name a login from cloudfield agent logins codex. Claude Code follows the order and switches in cloudfield agent logins")
	template := fs.String("template", "", "launch a saved task template instead of a prompt")
	cachedBase := fs.String("cached-base", "", "retry a launch from an exact accepted base commit")
	fallbackOrder := fs.String("fallback", "", fallbackHelp)
	noFallback := fs.Bool("no-fallback", false, noFallbackHelp)
	children := fs.String("children", "", "subsessions this session's agent may start: on or off for this session only (default: your setting, cloudfield subsessions)")
	idempotencyKey := fs.String("idempotency-key", "", "the key a failed or interrupted launch printed: the retry returns that launch's session instead of starting another (default: a new key)")
	noWait := fs.Bool("no-wait", false, "fail at once when the server has no memory or disk for the session, instead of waiting until it has")
	linearIssue := fs.String("linear-issue", "", "link the session to a Linear issue, https://linear.app/<workspace>/issue/<TEAM>-<number> (default: the first Linear issue link in the task)")
	branch := fs.String("branch", "", "name the new branch exactly, without a prefix (default: the agent names it)")
	from := fs.String("from", "", "start a new branch from this branch instead of the workspace base; optionally name it with --branch")
	cont := fs.String("continue-branch", "", "work on this existing branch instead of creating a new one; does not push")
	fromWorkspace := fs.Bool("from-workspace", false, "read --from or --continue-branch from the workspace instead of its mirror source")
	pr := fs.String("pr", "", "work on the head branch of this GitHub pull request `number`; does not push")
	machine := fs.String("machine", "", "run on this machine, by its name in cloudfield machine list, or on the main server with server (default: the one with the most room)")
	var repos stringList
	fs.Var(&repos, "repo", "also check out this workspace ID or name at /repos/<name> with its own session branch (repeatable)")
	params := kvFlag{}
	fs.Var(params, "param", "value for a template parameter, name=value (repeatable)")

	// A template launch carries no prompt, so the leading positional
	// argument is optional here.
	task := ""
	if len(args) > 0 && args[0] != "--" && (args[0] == "-" || !strings.HasPrefix(args[0], "-")) {
		task, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	loginGiven := false
	promptsGiven := false
	var emptySource string
	fs.Visit(func(f *flag.Flag) {
		loginGiven = loginGiven || f.Name == "login"
		promptsGiven = promptsGiven || f.Name == "permission-prompts"
		if (f.Name == "from" || f.Name == "continue-branch" || f.Name == "pr") && strings.TrimSpace(f.Value.String()) == "" {
			emptySource = f.Name
		}
	})
	if emptySource != "" {
		return fmt.Errorf("--%s needs a value", emptySource)
	}
	if loginGiven && *login == "" {
		return fmt.Errorf("--login needs a name: %s lists yours", listLoginsCommand(*agent))
	}
	rest := fs.Args()
	if task == "" && len(rest) > 0 {
		rest = rest[1:]
	}
	if i := slices.IndexFunc(rest, func(arg string) bool {
		name, _, _ := strings.Cut(arg, "=")
		switch name {
		case "--login", "-login", "--from", "-from", "--branch", "-branch", "--continue-branch", "-continue-branch", "--from-workspace", "-from-workspace", "--pr", "-pr", "--machine", "-machine":
			return true
		}
		return false
	}); i >= 0 {
		stop := fs.Arg(0)
		if parsed := len(args) - fs.NArg(); parsed > 0 && args[parsed-1] == "--" {
			stop = "--"
		}
		return fmt.Errorf(named("%s comes after %q, where cloudfield session reads no more flags, so it would be ignored; give it before %q"), rest[i], stop, stop)
	}
	if task == "" && fs.NArg() == 1 {
		task = fs.Arg(0)
	}
	*branch = strings.TrimSpace(*branch)
	*from, *cont = strings.TrimSpace(*from), strings.TrimSpace(*cont)
	branchStart := *from != "" || *cont != "" || *pr != "" || *fromWorkspace
	if *template != "" {
		if branchStart {
			return errors.New("--template launches a saved definition: drop --from, --continue-branch, --from-workspace and --pr")
		}
		if task != "" || fs.NArg() > 0 || *agent != "" || *model != "" || *effort != "" || *permission != "" || promptsGiven || *account != "" || *login != "" || *cachedBase != "" || *fallbackOrder != "" || *noFallback || len(repos) > 0 || *idempotencyKey != "" || *children != "" || *linearIssue != "" || *branch != "" || *machine != "" {
			return fmt.Errorf("--template launches a saved definition: drop the task prompt, --agent, --model, --effort, --permission, --permission-prompts, --account, --login, --cached-base, --fallback, --no-fallback, --repo, --children, --linear-issue, --branch, --machine, and --idempotency-key")
		}
		return launchTemplate(*workspace, *template, params)
	}
	switch {
	case *pr != "" && (*from != "" || *cont != "" || *branch != "" || *fromWorkspace):
		return errors.New("--pr selects the pull request's branch: drop --from, --continue-branch, --branch and --from-workspace")
	case *cont != "" && (*from != "" || *branch != ""):
		return errors.New("--continue-branch works on an existing branch: drop --from and --branch")
	case *fromWorkspace && *from == "" && *cont == "":
		return errors.New("--from-workspace requires --from or --continue-branch")
	case branchStart && *cachedBase != "":
		return errors.New("--cached-base applies only to a launch from the workspace base")
	}
	var pullRequest int
	if *pr != "" {
		n, err := strconv.Atoi(*pr)
		if err != nil || n <= 0 {
			return errors.New("--pr needs a positive GitHub pull request number")
		}
		pullRequest = n
	}
	if *mode != "" {
		wireMode, err := parseLaunchMode(*mode)
		if err != nil {
			return err
		}
		*mode = wireMode
	}
	fallbacks, err := parseFallback(*fallbackOrder, *noFallback)
	if err != nil {
		return err
	}
	if promptsGiven && *prompts != protocol.PermissionPromptsAsk && *prompts != protocol.PermissionPromptsAllow {
		return fmt.Errorf("--permission-prompts must be %s or %s", protocol.PermissionPromptsAsk, protocol.PermissionPromptsAllow)
	}
	if *children != "" && *children != "on" && *children != "off" {
		return fmt.Errorf("invalid --children %q: want on or off", *children)
	}
	if *agent == "" || fs.NArg() > 1 || (task == "" && *mode == "headless") {
		return errors.New(named("usage: cloudfield session [\"task\"|-] --agent <name> [--mode standard|enhanced|background] [--model <model>] [--effort <level>] [--permission root|default|isolated] [--permission-prompts ask|allow] [--workspace] [--account <member-id>] [--login <name>] [--fallback <member-id>,... | --no-fallback] [--cached-base <full-sha>] [--repo <workspace> ...] [--children on|off] [--linear-issue <url>] [[--from <branch>] [--branch <name>] | --continue-branch <branch> | --pr <number>] [--from-workspace] [--machine <name>|server] [--no-wait] [--idempotency-key <key>]\n   (a task is required with --mode background; - reads it from stdin)\n   or: cloudfield session --template <name> [--param k=v] [--workspace]\n   or: cloudfield session switch <session-id> --mode standard|enhanced\n   or: cloudfield session set <session-id> [--model <model>] [--effort <level>] [--permission-prompts allow|ask|follow]"))
	}
	fromStdin := task == "-"
	task, err = stdinText(task, "task", stdin)
	if err != nil {
		return err
	}
	return withControl(func(c *protocol.Client) error {
		var list protocol.WorkspaceListResult
		if err := c.Call(protocol.MethodWorkspaceList, struct{}{}, &list); err != nil {
			return err
		}
		wsID, err := pickWorkspace(list.Workspaces, *workspace)
		if err != nil {
			return err
		}
		// Only an option that needs a feature needs the answer: a plain
		// launch goes ahead, without waiting, when it cannot be read.
		var info protocol.ServerInfoResult
		if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil && (branchStart || len(repos) > 0 || *permission != "" || *prompts != "" || *login != "" || *machine != "") {
			return err
		}
		if branchStart && !slices.Contains(info.Features, protocol.FeatureBranchStart) {
			return fmt.Errorf("server %s cannot start a session from a branch or pull request; update the server with %s", info.ServerVersion, serverUpdateCommand(info))
		}
		if len(repos) > 0 && !slices.Contains(info.Features, protocol.FeatureMultiRepo) {
			return fmt.Errorf("--repo: server %s does not support sessions with several repositories; update the server with %s", info.ServerVersion, serverUpdateCommand(info))
		}
		if *permission != "" && !slices.Contains(info.Features, protocol.FeaturePermission) {
			return fmt.Errorf("--permission: server %s runs every agent as root and has no permission tiers; update the server with %s", info.ServerVersion, serverUpdateCommand(info))
		}
		if *prompts != "" && !slices.Contains(info.Features, protocol.FeatureAutoAllow) {
			return fmt.Errorf("--permission-prompts: server %s has no Always allow and asks every time; update the server with %s", info.ServerVersion, serverUpdateCommand(info))
		}
		if *login != "" {
			if err := requireLogins(info, "--login"); err != nil {
				return err
			}
		}
		params := launchParams(wsID, task, *agent, *mode, *model, *effort, *account, *cachedBase)
		params.FallbackAccountMemberIDs, params.NoFallback = fallbacks, *noFallback
		if *login != "" {
			if *agent == "codex" && *login != "default" {
				if err := requireCodexLogins(info); err != nil {
					return err
				}
				if *account != "" && *account != info.Member.ID || len(fallbacks) > 0 || *permission == "isolated" {
					return errors.New("a named Codex login requires your own account, Default or Root permission and no fallback")
				}
				params.NoFallback = true
			}
			id, err := launchLogin(c, info.Member.ID, *agent, *account, *login)
			if err != nil {
				return err
			}
			params.Login = id
		}
		if *machine != "" {
			if params.MachineID, err = launchMachine(c, info, *machine); err != nil {
				return err
			}
		}
		params.Children = *children
		params.Permission = *permission
		params.PermissionPrompts = *prompts
		params.LinearIssueURL = *linearIssue
		params.Branch = *branch
		params.FromBranch = cmp.Or(*from, *cont)
		params.ContinueBranch = *cont != ""
		params.FromWorkspace = *fromWorkspace
		params.PullRequest = pullRequest
		params.IdempotencyKey = cmp.Or(*idempotencyKey, cli.NewControlSessionID())
		for _, repo := range repos {
			id, err := workspaceIDIn(list.Workspaces, repo)
			if err != nil {
				return fmt.Errorf("--repo %s: %w", repo, err)
			}
			params.ExtraWorkspaceIDs = append(params.ExtraWorkspaceIDs, id)
		}
		// A server that keeps a launch it has no room for is asked to,
		// unless --no-wait.
		params.Wait = !*noWait && slices.Contains(info.Features, protocol.FeatureLaunchWait)
		res, failed := launchWaiting(c, params, os.Stderr, waitingLaunchEvery, launchCommand(params, fromStdin))
		if failed != nil {
			return launchError(failed, params, fromStdin)
		}
		if res.Replayed {
			_, _ = fmt.Fprintf(os.Stderr, "idempotency key %s already launched session %s; nothing new was launched\n", params.IdempotencyKey, res.Run.ID)
		}
		fmt.Println(launchedLine(res.Run))
		printLanded(c, res, *login)
		return nil
	})
}

// launchedLine is the line a launch prints: the session and its status,
// or for a session whose start waits on its owner, its status line with
// the reason.
func launchedLine(run protocol.Run) string {
	if domain.CarriedRefusal(run.Reason) {
		return statusLine(viewOf(run, "", nil, nil))
	}
	return fmt.Sprintf("session %s %s", run.ID, run.Status)
}

// waitingLaunchEvery is how often a launch the server keeps for want of
// room is asked after, and cancelWaitFor how long an interrupted command
// waits for the server to cancel it.
const (
	waitingLaunchEvery = 5 * time.Second
	cancelWaitFor      = 10 * time.Second
)

// errWaitEnded ends a command whose launch waited for room and did not
// become a running session: cancelled by an interrupt, left waiting, or
// started and failed. Its text is the whole message.
type errWaitEnded struct {
	text string
	code int
}

func (e *errWaitEnded) Error() string { return e.text }

// An interrupted command may leave a call in flight, which withControl
// must not wait behind.
func (e *errWaitEnded) Unwrap() error {
	if e.code == 130 {
		return errInterrupted
	}
	return nil
}

// launchWaiting launches params. While the server keeps the launch because
// it has no room, it says why on w, each time the server's refusal changes,
// and asks again every interval until the session has started or the wait
// ends. An interrupt cancels a waiting launch: nobody watches for a session
// that would start hours later. again is the command that follows the same
// launch, for when this one cannot.
func launchWaiting(c *protocol.Client, params protocol.RunLaunchParams, w io.Writer, interval time.Duration, again string) (protocol.RunLaunchResult, error) {
	interrupt := make(chan os.Signal, 2)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM)
	// A closed terminal must cancel the wait too, unless the command was
	// started to outlive it (nohup): Notify would undo that.
	if !signal.Ignored(syscall.SIGHUP) {
		signal.Notify(interrupt, syscall.SIGHUP)
	}
	defer signal.Stop(interrupt)
	waiting, said, started := "", "", ""
	starting := func() error {
		// Its session exists: an interrupt leaves it, as it leaves any launch.
		return &errWaitEnded{code: 130, text: fmt.Sprintf(named("interrupted; session %s has started: cloudfield kill %s stops it"), started, started)}
	}
	// left is how a command that stops watching says where the launch is.
	left := func(why string, code int) error {
		return &errWaitEnded{code: code, text: fmt.Sprintf("%s\nthe launch may still be waiting on the server and start later. To follow it, or cancel it with Ctrl-C, run:\n  %s", why, again)}
	}
	cancel := func() error {
		var ended protocol.LaunchWaiting
		done := make(chan error, 1)
		// The call in flight, if any, holds the connection until it returns.
		go func() {
			done <- c.Call(protocol.MethodLaunchWaitingCancel, protocol.LaunchWaitingCancelParams{ID: waiting}, &ended)
		}()
		gaveUp := time.After(cancelWaitFor)
		for {
			select {
			case err := <-done:
				var rpcErr *protocol.Error
				switch {
				case errors.As(err, &rpcErr) && rpcErr.Code == protocol.CodeInvalidState:
					// It started before the cancel reached it: the ID is its session's.
					started = waiting
					return starting()
				case err != nil:
					return left(fmt.Sprintf("interrupted; the waiting launch %s was not cancelled: %v", waiting, err), 130)
				case ended.State != "cancelled":
					return &errWaitEnded{code: 130, text: fmt.Sprintf("interrupted; the launch %s had already ended %s: %s", waiting, ended.State, ended.Refusal)}
				}
				return &errWaitEnded{code: 130, text: fmt.Sprintf("interrupted; the launch %s was waiting for room and is cancelled: nothing started", waiting)}
			case again := <-interrupt:
				// A second Ctrl-C gives up on the cancel. A terminal that
				// closes sends more than one signal, and those do not.
				if again != os.Interrupt {
					continue
				}
			case <-gaveUp:
			}
			return left("interrupted; the server did not confirm the cancel", 130)
		}
	}
	for {
		var res protocol.RunLaunchResult
		done := make(chan error, 1)
		go func() { done <- c.Call(protocol.MethodRunLaunch, params, &res) }()
		select {
		case err := <-done:
			if err != nil && waiting != "" {
				var rpcErr *protocol.Error
				if errors.As(err, &rpcErr) && (rpcErr.Code == protocol.CodeUnavailable || rpcErr.Code == protocol.CodeConflict) && strings.Contains(rpcErr.Message, "waited for room and ended") {
					// The wait is over without a session: the server says how.
					return protocol.RunLaunchResult{}, &errWaitEnded{code: 1, text: rpcErr.Message}
				}
				if started != "" {
					return protocol.RunLaunchResult{}, &errWaitEnded{code: 1, text: fmt.Sprintf("session %s started once the server had room, and asking after it failed: %v", started, err)}
				}
				return protocol.RunLaunchResult{}, left(err.Error(), 1)
			}
			if err != nil {
				return protocol.RunLaunchResult{}, err
			}
		case <-interrupt:
			if started != "" {
				return protocol.RunLaunchResult{}, starting()
			}
			if waiting != "" {
				return protocol.RunLaunchResult{}, cancel()
			}
			// Before the first answer the server may be provisioning the
			// session, which takes minutes, or keeping the launch: the
			// command ends as it always did and says how to find out.
			return protocol.RunLaunchResult{}, errInterrupted
		}
		switch {
		case res.Waiting != nil:
			waiting = res.Waiting.ID
			// The figures in a refusal differ at every try; its kind rarely does.
			if kind := strings.Map(dropDigits, res.Waiting.Refusal); kind != said {
				said = kind
				_, _ = fmt.Fprintf(w, "waiting for room on the server: launch %s, until %s (Ctrl-C cancels it; --no-wait fails at once): %s\n", waiting, res.Waiting.ExpiresAt, res.Waiting.Refusal)
			}
		case waiting == "":
			return res, nil
		// A launch that waited is answered as soon as its session exists,
		// before it is provisioned: a launch that did not wait answers
		// only then, and this command reports the same.
		case res.Run.Status == "queued" || res.Run.Status == "provisioning":
			started = res.Run.ID
		case domain.RunStatus(res.Run.Status).Final():
			return protocol.RunLaunchResult{}, &errWaitEnded{code: 1, text: fmt.Sprintf("session %s started once the server had room and ended %s: %s", res.Run.ID, res.Run.Status, res.Run.Reason)}
		default:
			// The replay is this command's own launch, not an earlier one.
			res.Replayed = false
			return res, nil
		}
		select {
		case <-time.After(interval):
		case <-interrupt:
			if started != "" {
				return protocol.RunLaunchResult{}, starting()
			}
			return protocol.RunLaunchResult{}, cancel()
		}
	}
}

func dropDigits(r rune) rune {
	if r >= '0' && r <= '9' {
		return -1
	}
	return r
}

var errInterrupted = errors.New("interrupted")

// The server finishes a call the user interrupts, except a launch it had
// not yet admitted, so callInterruptibly does not wait for it.
func callInterruptibly(c *protocol.Client, method string, params, result any) error {
	return interruptibly(func() error { return c.Call(method, params, result) })
}

// interruptibly returns errInterrupted on Ctrl-C without waiting for fn.
func interruptibly(fn func() error) error {
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupt)
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-interrupt:
		return errInterrupted
	}
}

// Without the server's answer the launch may be going on, so only then
// does launchError name the retry.
func launchError(err error, params protocol.RunLaunchParams, fromStdin bool) error {
	var rpcErr *protocol.Error
	var ended *errWaitEnded
	switch {
	case errors.As(err, &ended):
		return &exitStatusError{code: ended.code, err: err}
	case errors.Is(err, errInterrupted) && params.Wait:
		return &exitStatusError{code: 130, err: fmt.Errorf(named("%w; a launch the server had already accepted keeps starting, or waits for room when the server has none: cloudfield sessions lists it once it has started, and cloudfield kill <session-id> stops it then.\nto get its session id, to cancel it with Ctrl-C while it waits for room, or to launch it once if the server had not accepted it, run:\n  %s"), errInterrupted, launchCommand(params, fromStdin))}
	case errors.Is(err, errInterrupted):
		return &exitStatusError{code: 130, err: fmt.Errorf(named("%w; a launch the server had already accepted keeps starting: cloudfield sessions lists it, and cloudfield kill <session-id> stops it once it is listed.\nto get its session id, or to launch it once if the server had not accepted it, run:\n  %s"), errInterrupted, launchCommand(params, fromStdin))}
	case errors.As(err, &rpcErr):
		return cachedBaseLaunchError(err, params, fromStdin)
	}
	if params.Wait {
		return fmt.Errorf(named("%w\nthe launch may still be starting, or waiting for room on the server; cloudfield sessions lists it once it has started. To follow it without launching twice, run:\n  %s"), err, launchCommand(params, fromStdin))
	}
	return fmt.Errorf(named("%w\nthe launch may still be starting; cloudfield sessions lists it. To retry without launching twice, run:\n  %s"), err, launchCommand(params, fromStdin))
}

// The server fingerprints every launch param but the key, so
// launchCommand must reproduce params exactly or a retry with the same key
// conflicts.
func launchCommand(params protocol.RunLaunchParams, fromStdin bool) string {
	args := []string{verbatimCommand(), "session", "--agent", shellquote.Quote(params.Harness)}
	if params.Mode != "" {
		args = append(args, "--mode", modeName(params.Mode))
	}
	if params.Model != "" {
		args = append(args, "--model", shellquote.Quote(params.Model))
	}
	if params.Effort != "" {
		args = append(args, "--effort", shellquote.Quote(params.Effort))
	}
	if params.Permission != "" {
		args = append(args, "--permission", shellquote.Quote(params.Permission))
	}
	if params.PermissionPrompts != "" {
		args = append(args, "--permission-prompts", shellquote.Quote(params.PermissionPrompts))
	}
	args = append(args, "--workspace", shellquote.Quote(params.WorkspaceID))
	if params.AccountMemberID != "" {
		args = append(args, "--account", shellquote.Quote(params.AccountMemberID))
	}
	if params.Login != "" {
		args = append(args, "--login", shellquote.Quote(params.Login))
	}
	if len(params.FallbackAccountMemberIDs) > 0 {
		args = append(args, "--fallback", shellquote.Quote(strings.Join(params.FallbackAccountMemberIDs, ",")))
	}
	if params.NoFallback {
		args = append(args, "--no-fallback")
	}
	for _, id := range params.ExtraWorkspaceIDs {
		args = append(args, "--repo", shellquote.Quote(id))
	}
	if params.CachedBase != "" {
		args = append(args, "--cached-base", shellquote.Quote(params.CachedBase))
	}
	if params.Children != "" {
		args = append(args, "--children", params.Children)
	}
	if params.MachineID != "" {
		args = append(args, "--machine", shellquote.Quote(params.MachineID))
	}
	if params.LinearIssueURL != "" {
		args = append(args, "--linear-issue", shellquote.Quote(params.LinearIssueURL))
	}
	if params.FromBranch != "" {
		flag := "--from"
		if params.ContinueBranch {
			flag = "--continue-branch"
		}
		args = append(args, flag, shellquote.Quote(params.FromBranch))
	}
	if params.FromWorkspace {
		args = append(args, "--from-workspace")
	}
	if params.PullRequest != 0 {
		args = append(args, "--pr", strconv.Itoa(params.PullRequest))
	}
	if params.Branch != "" {
		args = append(args, "--branch", shellquote.Quote(params.Branch))
	}
	if !params.Wait {
		args = append(args, "--no-wait")
	}
	if params.IdempotencyKey != "" {
		args = append(args, "--idempotency-key", shellquote.Quote(params.IdempotencyKey))
	}
	if fromStdin {
		return strings.Join(append(args, "--", "-"), " ") + " < <the same task file>"
	}
	return strings.Join(append(args, "--", shellquote.Quote(params.Task)), " ")
}

func launchParams(workspace, task, agent, mode, model, effort, account, cachedBase string) protocol.RunLaunchParams {
	return protocol.RunLaunchParams{
		WorkspaceID:     workspace,
		Task:            task,
		Harness:         agent,
		Mode:            mode,
		Model:           model,
		Effort:          effort,
		AccountMemberID: account,
		CachedBase:      cachedBase,
	}
}

const (
	fallbackHelp   = "member IDs to launch on, in order, when the account's usage is exhausted, comma separated (default: every account you may use, most usage left first)"
	noFallbackHelp = "launch only on the requested account, even when its usage is exhausted"
)

func parseFallback(order string, none bool) ([]string, error) {
	if order == "" {
		return nil, nil
	}
	if none {
		return nil, errors.New("--fallback and --no-fallback cannot be used together")
	}
	ids := strings.Split(order, ",")
	for i, id := range ids {
		ids[i] = strings.TrimSpace(id)
		if ids[i] == "" {
			return nil, fmt.Errorf("--fallback %q has an empty member ID", order)
		}
	}
	return ids, nil
}

func setupOutput(err error) string {
	var rpcErr *protocol.Error
	if !errors.As(err, &rpcErr) || len(rpcErr.Data) == 0 {
		return ""
	}
	var failure protocol.SetupFailure
	if json.Unmarshal(rpcErr.Data, &failure) != nil {
		return ""
	}
	return failure.SetupOutput
}

// cachedBaseLaunchError turns a structured base-capture refusal into an
// explicit, copyable retry without changing ordinary RPC error handling.
// The retry differs from the refused launch, so it takes a new key.
func cachedBaseLaunchError(err error, params protocol.RunLaunchParams, fromStdin bool) error {
	var rpcErr *protocol.Error
	if params.FromBranch != "" || params.PullRequest != 0 || !errors.As(err, &rpcErr) || rpcErr == nil || len(rpcErr.Data) == 0 {
		return err
	}
	var failure protocol.MirrorFailure
	if json.Unmarshal(rpcErr.Data, &failure) != nil || failure.AcceptedCommit == "" {
		return err
	}
	params.CachedBase, params.IdempotencyKey = failure.AcceptedCommit, ""
	return fmt.Errorf("%s\nretry from cached %s with:\n  %s",
		rpcErr.Message, failure.AcceptedCommit, launchCommand(params, fromStdin))
}
