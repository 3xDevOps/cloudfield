package coordcli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const (
	maxChildTaskBytes    = 24 << 10
	maxChildRequestBytes = 60 << 10
)

const childUsage = `usage: aether-internal subsession <options|start|list|cancel|fetch|discard> [options]

Dispatch fresh-context subsessions on other agents and models, within what this
session's owner allows, and manage them. A subsession cannot start subsessions.
  options [--harness <agent>]   whether you may start subsessions, the limits,
                                and each agent and account with its state
                                (ready, exhausted, not-installed, not-signed-in,
                                off: your session owner turned it off);
                                --harness also lists that agent's models
  start --harness <agent> --purpose <words> (--task <text> | --task-file <path|->)
        [--model <id>] [--mode standard|enhanced|background]
        [--account <member-id>] [--idempotency-key <key>]
                                start a subsession from your last published commit;
                                commit first, uncommitted changes are not included;
                                --account takes your session owner's account or
                                one shared with them, as options lists
  list [--run-id <subsession>]  your subsessions with state, latest report, branch,
                                and account
  cancel --run-id <subsession>  stop a subsession, or drop it from the queue
  fetch --run-id <subsession>   copy its branch to refs/remotes/children/<subsession>
  discard --run-id <subsession> delete the checkout Cloudfield keeps for an ended
                                subsession, with the work no branch holds: this
                                cannot be undone

A subsession's report arrives in your inbox and wakes you; do not poll. So does a
notice that a subsession sat idle or waiting over an hour. Message a
subsession with send --to <subsession>; it asks you with ask --to <your session>.

Once a subsession's success report reaches your inbox and its turn ends,
Cloudfield checks that all its work is on its branch or yours and that it
can resume. If either check fails, the subsession stays open. Your inbox
and subsession list (kept_open) say why. If both pass, Cloudfield ends the
subsession. You can still fetch its work. Your next message reopens it in
the same conversation.

Once each open subsession has reported success or failure, you can report
success without cancelling any of them.
` + retryUsage

func childCommand(ctx context.Context, socket string, args []string, in io.Reader, errOut io.Writer) (any, error) {
	if len(args) == 0 {
		return nil, usageError("subsession requires a subcommand")
	}
	switch args[0] {
	case "options":
		fs := newFlags("subsession options")
		harness := fs.String("harness", "", "also list this agent's models")
		if err := parseFlags(fs, args[1:]); err != nil {
			return nil, err
		}
		var out protocol.ChildOptionsResult
		err := coordtransport.Call(ctx, socket, protocol.MethodChildOptions, protocol.ChildOptionsParams{Harness: *harness}, &out)
		return out, err
	case "start":
		return childStart(ctx, socket, args[1:], in, errOut)
	case "list":
		fs := newFlags("subsession list")
		runID := fs.String("run-id", "", "one subsession's session ID")
		if err := parseFlags(fs, args[1:]); err != nil {
			return nil, err
		}
		var out protocol.ChildListResult
		err := coordtransport.Call(ctx, socket, protocol.MethodChildList, protocol.ChildListParams{RunID: *runID}, &out)
		return out, err
	case "cancel", "fetch", "discard":
		fs := newFlags("subsession " + args[0])
		runID := fs.String("run-id", "", "the subsession's session ID")
		if err := parseFlags(fs, args[1:]); err != nil {
			return nil, err
		}
		if *runID == "" && fs.NArg() == 1 {
			*runID = fs.Arg(0)
		}
		if *runID == "" {
			return nil, usageError("subsession " + args[0] + " requires --run-id <subsession>")
		}
		child := protocol.ChildRunParams{RunID: *runID}
		switch args[0] {
		case "fetch":
			var out protocol.ChildFetchResult
			err := coordtransport.Call(ctx, socket, protocol.MethodChildFetch, child, &out)
			return out, err
		case "discard":
			var out protocol.ChildDiscardResult
			err := coordtransport.Call(ctx, socket, protocol.MethodChildDiscard, child, &out)
			return out, err
		}
		var out protocol.Child
		err := coordtransport.Call(ctx, socket, protocol.MethodChildCancel, child, &out)
		return out, err
	}
	return nil, usageError("unknown subsession command: " + args[0])
}

func childStart(ctx context.Context, socket string, args []string, in io.Reader, errOut io.Writer) (protocol.ChildReceipt, error) {
	fs := newFlags("subsession start")
	p := protocol.ChildStartParams{}
	fs.StringVar(&p.Harness, "harness", "", "agent")
	fs.StringVar(&p.Model, "model", "", "model id")
	fs.StringVar(&p.Mode, "mode", "", "standard, enhanced or background")
	fs.StringVar(&p.AccountMemberID, "account", "", "account member ID")
	fs.StringVar(&p.Purpose, "purpose", "", "3-8 words the dashboard shows")
	task := fs.String("task", "", "the subsession's task")
	taskFile := fs.String("task-file", "", "read the task from a file, or - for stdin")
	key := fs.String("idempotency-key", "", "stable key used to replay this start")
	if err := parseFlags(fs, args); err != nil {
		return protocol.ChildReceipt{}, err
	}
	if p.Harness == "" || p.Purpose == "" || fs.NArg() != 0 {
		return protocol.ChildReceipt{}, usageError("subsession start requires --harness, --purpose and --task or --task-file")
	}
	var err error
	if p.Task, err = readTask(*task, *taskFile, in); err != nil {
		return protocol.ChildReceipt{}, err
	}
	if p.IdempotencyKey, err = mutationKey("child", *key, errOut); err != nil {
		return protocol.ChildReceipt{}, err
	}
	if raw, marshalErr := json.Marshal(p); marshalErr == nil && len(raw) > maxChildRequestBytes {
		return protocol.ChildReceipt{}, usageError(fmt.Sprintf("the task escapes to a %d-byte request; the session socket takes %d; shorten the task", len(raw), maxChildRequestBytes))
	}
	var out protocol.ChildReceipt
	err = coordtransport.Call(ctx, socket, protocol.MethodChildStart, p, &out)
	return out, err
}

func readTask(task, file string, in io.Reader) (string, error) {
	switch {
	case task != "" && file != "":
		return "", usageError("choose one of --task and --task-file")
	case file == "":
		if task == "" {
			return "", usageError("subsession start requires --task or --task-file")
		}
		return task, nil
	}
	r := in
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return "", fmt.Errorf("read task file: %w", err)
		}
		defer f.Close() //nolint:errcheck // read-only
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, maxChildTaskBytes+1))
	if err != nil {
		return "", fmt.Errorf("read task: %w", err)
	}
	if len(data) > maxChildTaskBytes {
		return "", usageError(fmt.Sprintf("task exceeds %d bytes", maxChildTaskBytes))
	}
	return string(data), nil
}

const subsessionTopic = `Subsessions: separate Cloudfield sessions you start, then collect, on any
installed agent and model. Each has a fresh context and its own sandbox, branch
and setup time, and appears under this session in the dashboard, where people
can watch and steer it.
` + coordhooks.OneSessionRule + `
` + coordhooks.ReviewerRule + `
Reserve a subsession for a large, independent stream of work that:
- needs its own branch or pull request, or would conflict with your changes;
- would run for hours;
- or needs another agent, model, or harness, such as a review by another agent.
Don't use subsessions in excess unless there is a need to use them over
subagents/singular session workflows. When the user asks for subsessions, a
number of them or particular agents, do exactly that. A subsession can use its
own subagents.
Steps:
1. Commit what it needs: it starts from your last commit and sees only its task.
2. aether-internal subsession options --harness <agent>: whether you may start
   one, the limits, and each agent's state and models.
3. aether-internal subsession start --harness <agent> [--model <id>]
     --purpose "<3-8 words>" --task-file <file>
   The task states the goal, the files it owns, the files it must not touch, how
   to verify, and what its final report must contain. Use repository-relative
   paths: it runs in another sandbox.
4. Keep working on your part. Its report arrives in your inbox. When only
   subsessions remain, wait for them the way your role card says for this
   session: report waiting --for agents where mail wakes you, otherwise
   aether-internal inbox --wait 30 inside your turn.
   One idle or waiting for over an hour, or stopped
   on an error for a minute, is reported to your inbox: check it, then wake it
   with send --to <subsession> or stop it with subsession cancel.
5. aether-internal subsession fetch --run-id <id>, then merge or cherry-pick
   refs/remotes/children/<id> and verify. Once a subsession's success report
   reaches your inbox and its turn ends, Cloudfield ends the subsession if
   it can verify that all its work is on its branch or yours and that it can
   resume. You can still fetch its work, and send --to <id> reopens it in
   the same conversation. If either check fails, the subsession stays open.
   Your inbox and subsession list (kept_open) say why.
   Once each open subsession has reported success or failure, you can report
   success without cancelling any of them. Subsessions do not block other
   outcomes. If you start another after reporting success, your success
   waits for its result.
6. Cloudfield keeps an ended subsession's checkout while it holds work no
   branch has: leave it if the work matters, since your session's owner is
   asked about it once your session ends and can resume the subsession to save
   the work, or delete it with that work, which cannot be undone:
   aether-internal subsession discard --run-id <id>.
Cloudfield starts a Claude Code subsession on the owner's first login that
can serve its model, then tries shared accounts. A login billed per use
comes last. An agent does not choose or name a login.
--account picks the owner's account or one a teammate shared with the owner,
from the accounts options lists; a choice that is not signed in is refused
with the reason. A choice the owner turned off (state off) is refused; pick
one options lists as ready. This session's launch fallback can still move it
to another account the owner left on, as for any launch.
A subsession cannot start subsessions.
`

func writeSubsessionSkill(out io.Writer, status *protocol.CoordStatusResult) (int, error) {
	text := "Subsessions: this server offers none.\n"
	switch {
	case status == nil:
		text = "No mounted session socket: whether this session may start subsessions cannot be discovered.\n"
	case slices.Contains(status.Capabilities, protocol.MethodChildStart):
		text = subsessionTopic
	case slices.Contains(status.Capabilities, protocol.MethodChildOptions):
		text = coordhooks.NoSubsessionLine + "\n"
	}
	if _, err := io.WriteString(out, text); err != nil {
		return ExitFailure, fmt.Errorf("write subsessions skill: %w", err)
	}
	return ExitOK, nil
}
