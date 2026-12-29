package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/signinfile"
)

// readSignInsFile reads a regular file of at most signinfile.MaxFile,
// refusing anything else before it reads.
func readSignInsFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > signinfile.MaxFile {
		return nil, fmt.Errorf("%s is over the %d-byte limit of a sign-ins file", path, signinfile.MaxFile)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	content, err := io.ReadAll(io.LimitReader(f, signinfile.MaxFile+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(content) > signinfile.MaxFile {
		return nil, fmt.Errorf("%s is over the %d-byte limit of a sign-ins file", path, signinfile.MaxFile)
	}
	return content, nil
}

// importSignIns asks for the file's passphrase on the terminal, prints the
// server's preview and, once confirmed, adds what the preview showed and
// prints what happened to each sign-in. The write carries the preview's
// plan, which the server refuses if it no longer holds.
func importSignIns(c *protocol.Client, content []byte, dryRun, yes bool, in io.Reader, out io.Writer) error {
	pass, err := readPassphrase("Passphrase (input hidden): ")
	if err != nil {
		return err
	}
	p := protocol.MemberSignInsImportParams{Content: content, Passphrase: pass, DryRun: true}
	var preview protocol.MemberSignInsImportResult
	if err = c.Call(protocol.MethodMemberSignInsImport, p, &preview); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "from: exported %s, format %d, sha256 %s\n", preview.ExportedAt.Format(time.DateOnly), preview.Format, preview.SHA256)
	adds := 0
	for _, s := range preview.SignIns {
		b.WriteString(signInLine(s, true))
		if s.Outcome == protocol.SignInAdd {
			adds++
		}
	}
	if len(preview.SignIns) == 0 {
		b.WriteString("  none\n")
	}
	b.WriteString(signInAgainLine(preview.SignInAgain))
	b.WriteString("Import only a file you made: a sign-in from someone else runs your sessions on their account.\n")
	if adds == 0 || dryRun {
		b.WriteString("nothing was imported\n")
	}
	if _, err = io.WriteString(out, b.String()); err != nil {
		return fmt.Errorf("print the preview: %w; nothing was imported", err)
	}
	if adds == 0 || dryRun {
		return nil
	}
	if !yes {
		_, _ = fmt.Fprintf(out, "Import %s? [y/N]: ", counted(adds, "sign-in"))
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New(named("cloudfield import: nothing was imported"))
		}
	}
	p.DryRun, p.Plan = false, preview.Plan
	var res protocol.MemberSignInsImportResult
	if err = c.Call(protocol.MethodMemberSignInsImport, p, &res); err != nil {
		return err
	}
	return printSignInsImported(out, res)
}

// printSignInsImported prints what happened to each sign-in, the logins
// it added, which of them move, and the agents to sign in again here.
func printSignInsImported(out io.Writer, res protocol.MemberSignInsImportResult) error {
	var b strings.Builder
	skipped, failed, saved := 0, 0, 0
	var added, moved []string
	for _, s := range res.SignIns {
		b.WriteString(signInLine(s, false))
		switch {
		case s.Outcome == protocol.SignInSkip:
			skipped++
		case s.Outcome == protocol.SignInFailed:
			failed++
		case s.Agent == signinfile.Linear:
			saved++
		default:
			added = append(added, visible(s.Login)+" ("+visible(s.Agent)+")")
			if s.Moves {
				moved = append(moved, s.Agent+" "+visible(s.Login))
			}
		}
	}
	if len(added) == 0 {
		b.WriteString("added no logins\n")
	} else {
		fmt.Fprintf(&b, "added as logins: %s\n", strings.Join(added, ", "))
	}
	if len(moved) > 0 {
		fmt.Fprintf(&b, "moved here: %s. The vendor replaces these at each refresh, so each works on one server at a time: stop using them on the old server.\n", strings.Join(moved, ", "))
	}
	b.WriteString(signInAgainLine(res.SignInAgain))
	if res.SlackError != "" {
		b.WriteString("slack notice failed: " + visible(res.SlackError) + "\n")
	}
	if res.PanelError != "" {
		b.WriteString("assistant panel notice failed: " + visible(res.PanelError) + "\n")
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%s of %d failed; %d added, %d skipped", counted(failed, "sign-in"), len(res.SignIns), len(added)+saved, skipped)
	}
	return nil
}

// signInAgainLine names the agents to sign in again here, and is empty
// when there are none.
func signInAgainLine(agents []string) string {
	if len(agents) == 0 {
		return ""
	}
	names := make([]string, len(agents))
	for i, agent := range agents {
		names[i] = visible(agent)
	}
	return "sign in again here: " + strings.Join(names, ", ") + "\n"
}

// signInLine is one sign-in of a sign-ins file and what an import would do
// or did with it.
func signInLine(s protocol.MemberSignInImport, preview bool) string {
	what := s.Kind
	if s.Account != "" {
		what += "; the file says " + s.Account
	}
	var action string
	switch s.Outcome {
	case protocol.SignInAdd:
		action = fmt.Sprintf("added as login %s, not shared", quoted(s.Login))
	case protocol.SignInSkip:
		action = "skipped: " + escapeInvisible(s.Reason)
	default:
		action = "failed: " + escapeInvisible(s.Reason)
	}
	if preview {
		action = map[string]string{
			protocol.SignInAdd:  "would add" + strings.TrimPrefix(action, "added"),
			protocol.SignInSkip: "would skip: " + escapeInvisible(s.Reason),
		}[s.Outcome]
	}
	if s.Outcome == protocol.SignInAdd && s.Agent == signinfile.Linear {
		action = map[bool]string{false: "saved as your Linear key", true: "would save as your Linear key"}[preview]
	}
	if s.Moves && s.Outcome != protocol.SignInSkip && s.Outcome != protocol.SignInFailed {
		action += "; MOVES"
	}
	return fmt.Sprintf("%-8s %-10s %s  %s\n", s.Agent, visible(s.Login), visible(what), action)
}
