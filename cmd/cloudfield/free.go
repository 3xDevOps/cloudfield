package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "free",
		short:   "free an open session's sandbox now: its work is committed to its branch, then the sandbox is removed with the files git ignores; the session stays open, and a message or cloudfield resume starts a new sandbox",
		usage:   "cloudfield free <session-id>",
		example: "cloudfield free run-d6ay38tj8j",
		guides:  map[string]string{"free": "docs/failure-handling.md#free-a-sandbox-now"},
		run:     runFree,
	})
}

func runFree(args []string) error {
	if len(args) < 1 {
		return errors.New(named("usage: cloudfield free <session-id>"))
	}
	return withControl(func(c *protocol.Client) error {
		return freeSandbox(c, os.Stdout, args[0])
	})
}

// freeSandbox has the server release runID's sandbox, then says how the
// session stands: the release's step while it goes on, or how a session
// left with no sandbox starts a new one.
func freeSandbox(c *protocol.Client, w io.Writer, runID string) error {
	if err := c.Call(protocol.MethodRunRelease, protocol.RunIDParams{RunID: runID}, nil); err != nil {
		return runNotFound(runID, err)
	}
	r, err := getRun(c, runID)
	if err != nil {
		return fmt.Errorf("%s session %s succeeded; reading its status failed: %w", protocol.MethodRunRelease, runID, err)
	}
	s := r.Sandbox
	if s != nil && s.State == protocol.SandboxReleasing {
		_, err = fmt.Fprintf(w, named("session %s freeing its sandbox: %s; the server finishes it, and cloudfield sessions %s shows the outcome\n"), r.ID, s.Step, r.ID)
		return err
	}
	if err = printEnd(w, r); err != nil || s == nil || s.State != protocol.SandboxNone || domain.RunStatus(r.Status).Terminal() {
		return err
	}
	if r.Paused {
		_, err = fmt.Fprintf(w, named("it is paused and has no sandbox; cloudfield resume %s un-pauses it and starts a new one\n"), r.ID)
		return err
	}
	_, err = fmt.Fprintf(w, named("it has no sandbox; a message or cloudfield resume %s starts a new one\n"), r.ID)
	return err
}

// holdingSandboxes lists, for a start err refused at the live session limit,
// the member's sessions that hold a sandbox with the command that frees
// each; empty for any other error. Titles are text a session wrote.
func holdingSandboxes(err error) string {
	var rpcErr *protocol.Error
	if !errors.As(err, &rpcErr) || len(rpcErr.Data) == 0 {
		return ""
	}
	var limit protocol.LiveSessionLimit
	if json.Unmarshal(rpcErr.Data, &limit) != nil || len(limit.Holding) == 0 {
		return ""
	}
	out := "sessions that hold a sandbox, least recently used first; freeing one makes room and keeps the session open:\n"
	for _, live := range limit.Holding {
		out += fmt.Sprintf(named("  cloudfield free %s    # %s\n"), printable(live.RunID), printable(live.Title))
	}
	return out
}
