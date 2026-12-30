package coordcli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const (
	maxChildTaskBytes    = 24 << 10
	maxChildRequestBytes = 60 << 10
)

const childUsage = `usage: cloudfield-internal subsession <options|start|list|cancel|fetch|discard> [options]

Dispatch fresh-context subsessions on other agents and models, within what this
session's owner allows, and manage them. A subsession cannot start subsessions.
  options [--harness <agent>]   whether you may start subsessions, the limits,
                                and each agent with its state
                                (ready, exhausted, not-installed, not-signed-in,
                                off: your session owner turned it off);
                                --harness also lists that agent's models
  start --harness <agent> --purpose <words> (--task <text> | --task-file <path|->)
        [--model <id>] [--mode standard|enhanced|background]
        [--idempotency-key <key>]
                                start a subsession from your last published commit;
                                commit first, uncommitted changes are not included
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
After success the subsession stays open for follow-up until its parent or a person
ends it. Cloudfield releases a dedicated sandbox after 48 hours without
use by default. Releasing the sandbox does not close the subsession.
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
2. cloudfield-internal subsession options --harness <agent>: whether you may start
   one, the limits, and each agent's state and models.
3. cloudfield-internal subsession start --harness <agent> [--model <id>]
     --purpose "<3-8 words>" --task-file <file>
   The task states the goal, the files it owns, the files it must not touch, how
   to verify, and what its final report must contain. Use repository-relative
   paths: it runs in another sandbox.
4. Keep working on your part. Its report arrives in your inbox. When only
   subsessions remain, wait for them the way your role card says for this
   session: report waiting --for agents where mail wakes you, otherwise
   cloudfield-internal inbox --wait 30 inside your turn.
   One idle or waiting for over an hour, or stopped
   on an error for a minute, is reported to your inbox: check it, then wake it
   with send --to <subsession> or stop it with subsession cancel.
5. cloudfield-internal subsession fetch --run-id <id>, then merge or cherry-pick
   refs/remotes/children/<id> and verify, then end it with
   cloudfield-internal subsession cancel --run-id <id>. A success report is refused
   while any subsession is open, even one that reported; other outcomes are not.
   Nothing refuses a subsession you start after your success: end it too.
6. Cloudfield keeps an ended subsession's checkout while it holds work no
   branch has: leave it if the work matters, since your session's owner is
   asked about it once your session ends and can resume the subsession to save
   the work, or delete it with that work, which cannot be undone:
   cloudfield-internal subsession discard --run-id <id>.
A subsession uses its owner's login. With the same agent it keeps the
parent's login. Pick an agent that options lists as ready; agents cannot
choose a login.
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
