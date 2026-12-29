package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const (
	memberAssistantUsage      = "usage: cloudfield member assistant [--auto-approve on|off]\n       cloudfield member assistant rules [--revoke <id>]\n       cloudfield member assistant resume [--digest <digest>]\n       cloudfield member assistant memory pull [--private] <dir>\n       cloudfield member assistant memory push [--yes] <dir>"
	memberAssistantRulesUsage = "usage: cloudfield member assistant rules [--revoke <id>]"
)

// memberAssistant implements `cloudfield member assistant`: without flags it
// shows the caller's assistant settings; --auto-approve changes whether the
// assistant launches, messages and stops runs and saves the environment
// without a card. A member sets only their own.
func memberAssistant(args []string) error {
	if len(args) > 0 && args[0] == "rules" {
		return memberAssistantRules(args[1:])
	}
	if len(args) > 0 && args[0] == "memory" {
		return memberAssistantMemory(args[1:])
	}
	if len(args) > 0 && args[0] == "resume" {
		return memberAssistantResume(args[1:])
	}
	fs := newFlagSet("member assistant")
	auto := fs.String("auto-approve", "", "on or off")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, named(memberAssistantUsage))
	}
	if fs.NArg() > 0 {
		return errors.New(named(memberAssistantUsage))
	}
	var p protocol.AssistantSettingsParams
	switch *auto {
	case "":
	case "on", "off":
		on := *auto == "on"
		p.AutoApprove = &on
	default:
		return fmt.Errorf("--auto-approve %q: want on or off", *auto)
	}
	return withControl(func(c *protocol.Client) error { return assistantSettings(c, os.Stdout, p) })
}

func assistantSettings(c *protocol.Client, w io.Writer, p protocol.AssistantSettingsParams) error {
	var settings protocol.AssistantSettings
	if err := c.Call(protocol.MethodAssistantSettings, p, &settings); err != nil {
		return err
	}
	var status protocol.AssistantStatus
	statusErr := c.Call(protocol.MethodAssistantStatus, nil, &status)
	held := statusErr == nil && status.Resume != nil
	state := "off: each action below waits for your approval on a card"
	switch {
	case settings.AutoApprove && held:
		state = "on, held: each action below waits for your approval on a card until you resume"
	case settings.AutoApprove:
		state = "on: the actions below run without a card, noted in the transcript first"
	}
	out := "auto-approve  " + state + "\n" +
		"covers        launching sessions, messaging and stopping your own sessions, saving your environment\n" +
		"always asks   messaging or stopping another member's session\n" +
		"not covered   the assistant's own shell and file tools, which never ask\n"
	if held {
		out += fmt.Sprintf("held          since %s: your approval rules, grants and auto-approval pass nothing until you run %s\n",
			heldSince(*status.Resume), named("cloudfield member assistant resume"))
	}
	if _, err := io.WriteString(w, out); err != nil {
		return err
	}
	if statusErr != nil {
		return fmt.Errorf("read the size of the Assistant's files: %w", statusErr)
	}
	d := status.Disk
	if d == nil {
		return nil
	}
	measured := d.MeasuredAt
	if at, err := time.Parse(time.RFC3339, d.MeasuredAt); err == nil {
		measured = at.Local().Format("2006-01-02 15:04")
	}
	line := fmt.Sprintf("files         %s of %s (conversation %s, history %s; measured %s)\n",
		protocol.DiskSize(d.Bytes), protocol.DiskSize(d.LimitBytes), protocol.DiskSize(d.Parts.Home), protocol.DiskSize(d.Parts.History), measured)
	if d.Uncounted {
		line = fmt.Sprintf("files         too many files and folders to measure (measured %s); New conversation deletes the conversation files\n", measured)
	}
	_, err := io.WriteString(w, line)
	return err
}

// memberAssistantRules implements `cloudfield member assistant rules`: it lists
// the caller's approval rules, or with --revoke deletes one. Rules are
// created only by approving a card with Always approve in the Cloudfield app.
func memberAssistantRules(args []string) error {
	fs := newFlagSet("member assistant rules")
	revoke := fs.String("revoke", "", "the id of the rule to revoke")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, named(memberAssistantRulesUsage))
	}
	if fs.NArg() > 0 {
		return errors.New(named(memberAssistantRulesUsage))
	}
	return withControl(func(c *protocol.Client) error { return assistantRules(c, os.Stdout, *revoke) })
}

func assistantRules(c *protocol.Client, w io.Writer, revoke string) error {
	if revoke != "" {
		if err := c.Call(protocol.MethodAssistantRuleRevoke, protocol.AssistantRuleRevokeParams{ID: revoke}, nil); err != nil {
			return err
		}
		_, err := fmt.Fprintf(w, "revoked %s: the cards it passed ask again\n", revoke)
		return err
	}
	var res protocol.AssistantRulesResult
	if err := c.Call(protocol.MethodAssistantRules, nil, &res); err != nil {
		return err
	}
	if len(res.Rules) == 0 {
		_, err := fmt.Fprintln(w, "no approval rules; approve a card with Always approve in the Cloudfield app to add one")
		return err
	}
	day := func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }
	for _, r := range res.Rules {
		used := "never used"
		if !r.LastUsedAt.IsZero() {
			used = fmt.Sprintf("%d uses, last %s", r.Uses, day(r.LastUsedAt))
		}
		line := fmt.Sprintf("%s  created %s, %s\n  %s\n  from: %s\n", printable(r.ID), day(r.CreatedAt), used, printable(r.Wording), printable(r.Summary))
		if r.Inactive != "" {
			line += "  Inactive: " + printable(r.Inactive) + "\n"
		}
		if _, err := io.WriteString(w, line); err != nil {
			return err
		}
	}
	return nil
}
