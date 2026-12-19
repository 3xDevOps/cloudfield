package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const resumeUsage = "usage: cloudfield resume <session-id> [--account <member-id>] [--login <name>] [--on-its-own]"

func init() {
	register(command{
		name:  "resume",
		short: "resume a session: un-pause or wake it, start a Standard session's agent that is not running, or reopen an ended session in a new sandbox on its branch",
		usage: "cloudfield resume <session-id> [--account <member-id>] [--login <name>] [--on-its-own]",
		example: "cloudfield resume run-d6ay38tj8j\n" +
			"cloudfield resume run-d6ay38tj8j --login work",
		flags: true,
		run:   func(args []string) error { return runResume("resume", args) },
	})
}

func runResume(name string, args []string) error {
	fs := newFlagSet(name)
	var p protocol.RunResumeParams
	fs.StringVar(&p.AccountMemberID, "account", "", "member ID whose shared agent account an ended session reopens on (default: the account the session records)")
	fs.StringVar(&p.Login, "login", "", "the login an ended session reopens on, by name or id; cloudfield agent logins lists yours (default: the login the session records)")
	fs.BoolVar(&p.Detach, "on-its-own", false, "resume a subsession without its parent session, as when that parent has ended or is in Finished: review: it then reports to no parent")
	id, err := parseLeadingArg(fs, args)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, named(resumeUsage))
	}
	p.RunID = id
	return withControl(func(c *protocol.Client) error {
		return resumeRun(c, os.Stdout, p)
	})
}

// resumeRun resumes p.RunID and says what that did: reopened it, woke it,
// un-paused it, or started a Standard session's agent on the conversation
// it records. A sandbox still starting, or one that did not start, is said
// instead of the conversation. When no conversation is open after it, or
// the server refused and the session is still open, it says why and how to
// open one.
func resumeRun(c *protocol.Client, w io.Writer, p protocol.RunResumeParams) error {
	before, err := getRun(c, p.RunID)
	if err != nil {
		return err
	}
	method := protocol.MethodRunResume
	ended := domain.RunStatus(before.Status).Terminal()
	if before.Harness == "codex" && (domain.LoginID(p.Login).Added() || domain.LoginID(before.AccountLogin).Added() && (p.AccountMemberID != "" || p.Login != "")) {
		return fmt.Errorf("select a named Codex login only on a new session")
	}
	chosen := p.AccountMemberID != "" || p.Login != "" || p.Detach
	if ended || chosen {
		var info protocol.ServerInfoResult
		if err = c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
			return err
		}
		switch {
		case slices.Contains(info.Features, protocol.FeatureSandbox):
			if p.Login != "" {
				if p.Login, err = launchLogin(c, info.Member.ID, before.Harness, p.AccountMemberID, p.Login); err != nil {
					return err
				}
			}
		case chosen:
			return fmt.Errorf("--account, --login and --on-its-own: server %s lacks the %q feature and resumes a session only as it was; update the server with %s", info.ServerVersion, protocol.FeatureSandbox, serverUpdateCommand(info))
		default:
			// A server without the feature reopens an ended session, one
			// that kept its sandbox, only through run.relaunch.
			method = protocol.MethodRunRelaunch
		}
	}
	if err = c.Call(method, p, nil); err != nil {
		if got, getErr := getRun(c, p.RunID); getErr == nil && !domain.RunStatus(got.Status).Terminal() {
			_ = printConversation(w, got, !denied(err))
		}
		return runNotFound(p.RunID, err)
	}
	r, err := getRun(c, p.RunID)
	if err != nil {
		return fmt.Errorf("%s session %s succeeded; reading its status failed: %w", method, p.RunID, err)
	}
	status := r.Status
	if r.Paused {
		status = "paused"
	}
	if _, err := fmt.Fprintf(w, "session %s %s\n", r.ID, status); err != nil {
		return err
	}
	var did []string
	if ended && !domain.RunStatus(r.Status).Terminal() {
		did = append(did, "reopened the session")
	}
	if before.AsleepSince != nil && r.AsleepSince == nil {
		did = append(did, "woke the session")
	}
	if !ended && before.Paused && !r.Paused {
		did = append(did, "un-paused the session")
	}
	if standardRun(r) && before.ConversationError != "" && r.ConversationError == "" {
		did = append(did, "started its agent on the conversation it records")
	}
	if len(did) > 0 {
		if _, err := fmt.Fprintln(w, strings.Join(did, ", then ")); err != nil {
			return err
		}
	}
	if said, err := printSandbox(w, r, true); said || err != nil {
		return err
	}
	return printConversation(w, r, true)
}

// printSandbox says that r's sandbox is starting, that one starts after the
// release under way, or why it has none and how to start one: a removal at
// its disk limit or a failed start. resumed is true right after a person's
// Resume, which a removal at the disk limit under way then answers. said is
// false for a sandbox that is up or asleep, and for a paused session that
// has none.
func printSandbox(w io.Writer, r protocol.Run, resumed bool) (said bool, err error) {
	switch s := r.Sandbox; {
	case s == nil:
		return false, nil
	// The call before this read started the build, and its answer can be
	// ahead of the build's first step.
	case s.State == protocol.SandboxStarting, s.State == protocol.SandboxNone && s.ReleasedAt != nil && s.Error == "" && !r.Paused:
		line := "its sandbox is starting"
		if s.Step != "" {
			line += ": " + s.Step
		}
		_, err = fmt.Fprintln(w, line+"; a message sent now is delivered once it is up")
		return true, err
	case s.State == protocol.SandboxReleasing && s.ReleasedFor == protocol.ReleasedForDisk && resumed:
		_, err = fmt.Fprintln(w, "its sandbox is being removed at its disk limit, and a new one starts once that is done; a message sent now is delivered once it is up")
		return true, err
	case s.State == protocol.SandboxReleasing && s.ReleasedFor == protocol.ReleasedForDisk:
		_, err = fmt.Fprintf(w, named("its sandbox is being removed at its disk limit; a message sent now waits until a person resumes the session\n  cloudfield resume %s    # starts a new sandbox once that is done\n"), r.ID)
		return true, err
	case s.State == protocol.SandboxReleasing:
		_, err = fmt.Fprintln(w, "its sandbox is being released, and a new one starts once that is done; a message sent now is delivered once it is up")
		return true, err
	case s.ReleasedFor == protocol.ReleasedForDisk:
		_, err = fmt.Fprintf(w, named("its sandbox was removed at its disk limit: %s\n  cloudfield resume %s    # starts a new sandbox\n"), printable(s.Error), r.ID)
		return true, err
	case s.Error != "":
		_, err = fmt.Fprintf(w, named("its sandbox did not start: %s\n  cloudfield resume %s    # starts a new sandbox\n"), printable(s.Error), r.ID)
		return true, err
	}
	return false, nil
}
