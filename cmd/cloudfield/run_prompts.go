package main

import (
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

var promptStates = map[string]string{"allow": protocol.AutoAllowOn, "ask": protocol.AutoAllowOff, "follow": protocol.AutoAllowInherit}

// ownPrompts is the session's own Always allow choice, which
// run.auto_allow.set must be told it replaces.
func ownPrompts(r protocol.Run) string {
	switch {
	case r.AutoAllow != nil && r.AutoAllow.From == domain.AutoAllowSession:
		return protocol.AutoAllowOn
	case r.AutoAllowOff == domain.AutoAllowSession:
		return protocol.AutoAllowOff
	}
	return protocol.AutoAllowInherit
}

// promptsLine is how a session's permission requests are answered, for a
// running Enhanced session on a server with Always allow; empty otherwise.
func promptsLine(r protocol.Run) string {
	if a := r.AllowForNow; a != nil {
		return fmt.Sprintf(named("temporary Always allow until %s, set by %s at %s. The member can stop it with cloudfield allow-for-now off"), a.ExpiresAt, a.SetBy, a.SetAt)
	}
	switch a := r.AutoAllow; {
	case a != nil && a.Source == domain.AutoAllowSourceDefault:
		return fmt.Sprintf(named("always allow by default since %s, following the launcher's setting. Use cloudfield session set %s --permission-prompts ask to review future tool requests"), a.SetAt, r.ID)
	case a != nil && a.From == domain.AutoAllowMember:
		return fmt.Sprintf(named("always allow, from %s's setting since %s; a person changes that setting in the dashboard under Settings > Launch, and cloudfield session set %s --permission-prompts ask turns it off for this session"), a.SetBy, a.SetAt, r.ID)
	case a != nil && a.From == domain.AutoAllowParent:
		return fmt.Sprintf(named("always allow, inherited from its parent session, turned on by %s at %s; cloudfield session set %s --permission-prompts ask turns it off for this session"), a.SetBy, a.SetAt, r.ID)
	case a != nil:
		return fmt.Sprintf(named("always allow, turned on by %s at %s from the %s; cloudfield session set %s --permission-prompts ask turns it off"), a.SetBy, a.SetAt, a.Client, r.ID)
	case r.AutoAllowLostBy != "":
		return fmt.Sprintf(named("ask: always allow was turned off because %s may no longer steer this session; cloudfield session set %s --permission-prompts allow turns it on"), r.AutoAllowLostBy, r.ID)
	case r.AutoAllowOff == domain.AutoAllowSession:
		return "ask, set on this session"
	case r.AutoAllowOff == domain.AutoAllowParent:
		return "ask, set on its parent session"
	}
	return ""
}

// needAutoAllow refuses flag on a server that would drop it and ask.
func needAutoAllow(c *protocol.Client, flag string) error {
	var info protocol.ServerInfoResult
	if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
		return err
	}
	if !slices.Contains(info.Features, protocol.FeatureAutoAllow) {
		return fmt.Errorf("%s: server %s has no Always allow and asks every time; update the server with %s", flag, info.ServerVersion, serverUpdateCommand(info))
	}
	return nil
}

func setPermissionPrompts(c *protocol.Client, w io.Writer, runID, state string) error {
	if err := needAutoAllow(c, "--permission-prompts"); err != nil {
		return err
	}
	r, err := getRun(c, runID)
	if err != nil {
		return err
	}
	// The record shows the session's own choice only while it runs and its
	// chooser may steer it. Asking again is what the person typed whatever
	// that choice is, so a hidden one is replaced too; for the others the
	// server's refusal stands.
	was := []string{ownPrompts(r)}
	if state == protocol.AutoAllowOff {
		was = append(was, protocol.AutoAllowOn, protocol.AutoAllowOff, protocol.AutoAllowInherit)
	}
	var res protocol.RunResult
	for _, read := range was {
		err = c.Call(protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: r.ID, State: state, Was: read}, &res)
		var perr *protocol.Error
		if !errors.As(err, &perr) || perr.Code != protocol.CodeConflict {
			break
		}
	}
	if err != nil {
		return err
	}
	line := promptsLine(res.Run)
	switch {
	case line != "":
	case state == protocol.AutoAllowInherit:
		line = "no choice of its own: it follows its parent session, else its owner's setting"
	default:
		line = "ask"
	}
	_, err = fmt.Fprintf(w, "session %s permission prompts: %s\nOnly future Enhanced tool requests change. The agent keeps its launch flags.\n", r.ID, line)
	return err
}
