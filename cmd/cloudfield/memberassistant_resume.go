package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const memberAssistantResumeUsage = "usage: cloudfield member assistant resume [--digest <digest>]"

// memberAssistantResume implements `cloudfield member assistant resume`:
// without --digest it lists what the hold keeps since the caller turned the
// Assistant off; with the digest that list printed, it resumes them.
func memberAssistantResume(args []string) error {
	fs := newFlagSet("member assistant resume")
	digest := fs.String("digest", "", "the digest the list printed")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, named(memberAssistantResumeUsage))
	}
	if fs.NArg() > 0 {
		return errors.New(named(memberAssistantResumeUsage))
	}
	return withControl(func(c *protocol.Client) error { return assistantResume(c, os.Stdout, *digest) })
}

// assistantResume prints what the hold keeps, read from assistant.status,
// or with digest resumes it through assistant.resume.
func assistantResume(c *protocol.Client, w io.Writer, digest string) error {
	if digest == "" {
		var st protocol.AssistantStatus
		if err := c.Call(protocol.MethodAssistantStatus, nil, &st); err != nil {
			return err
		}
		switch {
		case st.Resume != nil:
			return printResume(w, *st.Resume)
		case !st.UseAssistant:
			_, err := fmt.Fprintln(w, "the assistant is off: turn on Settings → Assistant → Use the Assistant, then resume what it kept")
			return err
		}
		_, err := fmt.Fprintln(w, "nothing is held")
		return err
	}
	var res protocol.AssistantResumeResult
	err := c.Call(protocol.MethodAssistantResume, protocol.AssistantResumeParams{Digest: digest}, &res)
	var rpcErr *protocol.Error
	if errors.As(err, &rpcErr) && rpcErr.Code == protocol.CodeConflict {
		var list protocol.AssistantResume
		if json.Unmarshal(rpcErr.Data, &list) == nil {
			if werr := printResume(w, list); werr != nil {
				return werr
			}
		}
		return err
	}
	if err != nil {
		return err
	}
	line := "nothing is held"
	if res.Resumed {
		line = "resumed: the hold is lifted; a Pause or a revoked grant still stops what it covers"
	}
	_, err = fmt.Fprintln(w, line)
	return err
}

func heldSince(list protocol.AssistantResume) string {
	if t, err := time.Parse(time.RFC3339, list.HeldSince); err == nil {
		return t.Local().Format("2006-01-02 15:04")
	}
	return list.HeldSince
}

func printResume(w io.Writer, list protocol.AssistantResume) error {
	var b strings.Builder
	fmt.Fprintf(&b, "held since %s: these pass nothing until you resume:\n", heldSince(list))
	pause := strings.NewReplacer(protocol.AssistantResumePaused, named("paused until cloudfield grant resume"))
	for _, it := range list.Items {
		fmt.Fprintf(&b, "  %s\n", printable(pause.Replace(it.Wording)))
		if it.Inactive != "" {
			fmt.Fprintf(&b, "    Inactive: %s\n", printable(pause.Replace(it.Inactive)))
		}
	}
	fmt.Fprintf(&b, named("Resume: cloudfield member assistant resume --digest %s\n"), list.Digest)
	_, err := io.WriteString(w, b.String())
	return err
}
