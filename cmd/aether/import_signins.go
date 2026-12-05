package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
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
// server's preview and, once confirmed, writes what the preview showed and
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
	writes := 0
	for _, s := range preview.SignIns {
		b.WriteString(signInLine(s, true))
		if s.Outcome != protocol.SignInSkip {
			writes++
		}
	}
	if len(preview.SignIns) == 0 {
		b.WriteString("  none\n")
	}
	b.WriteString(noHomeLine(preview.NoHome))
	b.WriteString(sharedLine(preview.Shared))
	b.WriteString("Import only a file you made: a sign-in from someone else runs your sessions on their account.\n")
	if writes == 0 || dryRun {
		b.WriteString("nothing was imported\n")
	}
	if _, err = io.WriteString(out, b.String()); err != nil {
		return fmt.Errorf("print the preview: %w; nothing was imported", err)
	}
	if writes == 0 || dryRun {
		return nil
	}
	if !yes {
		_, _ = fmt.Fprintf(out, "Import %s? [y/N]: ", counted(writes, "sign-in"))
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New("cloudfield import: nothing was imported")
		}
	}
	p.DryRun, p.Plan = false, preview.Plan
	var res protocol.MemberSignInsImportResult
	if err = c.Call(protocol.MethodMemberSignInsImport, p, &res); err != nil {
		return err
	}
	return printSignInsImported(out, res)
}

// printSignInsImported prints what happened to each sign-in, which logins
// that move were written, and what is left to do here.
func printSignInsImported(out io.Writer, res protocol.MemberSignInsImportResult) error {
	var b strings.Builder
	wrote, skipped, failed := 0, 0, 0
	var moved []string
	github := false
	for _, s := range res.SignIns {
		b.WriteString(signInLine(s, false))
		switch s.Outcome {
		case protocol.SignInSkip:
			skipped++
		case protocol.SignInFailed:
			failed++
		default:
			wrote++
			if s.Moves {
				moved = append(moved, s.Agent+" "+visible(s.Login))
			}
			github = github || s.Agent == signinfile.GitHub
		}
	}
	fmt.Fprintf(&b, "wrote %s\n", counted(wrote, "sign-in"))
	if len(moved) > 0 {
		fmt.Fprintf(&b, "moved here: %s. The vendor replaces these at each refresh, so each works on one server at a time: stop using them on the old server.\n", strings.Join(moved, ", "))
	}
	if github {
		b.WriteString("for a commit signing key here: run cloudfield github connect\n" +
			"the old server's signing key stays on your GitHub account until you remove it there\n")
	}
	b.WriteString(noHomeLine(res.NoHome))
	b.WriteString(sharedLine(res.Shared))
	if res.SlackError != "" {
		b.WriteString("slack notice failed: " + visible(res.SlackError) + "\n")
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%s of %d failed; %d written, %d skipped", counted(failed, "sign-in"), len(res.SignIns), wrote, skipped)
	}
	return nil
}

// noHomeLine says what to do when n sign-ins were skipped because the
// member has no home on this server yet, and is empty when n is 0.
func noHomeLine(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("skipped %s: you have no home on this server yet; start a session or cloudfield terminal here, then import again\n", counted(n, "sign-in"))
}

// sharedLine says what to do when n sign-ins were skipped because the
// member's account is shared, and is empty when n is 0.
func sharedLine(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("skipped %s: your account is shared; stop sharing it (cloudfield account revoke <member-id>), then import again\n", counted(n, "sign-in"))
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
	case protocol.SignInWrite:
		action = "wrote ~/" + map[string]string{signinfile.Claude: signinfile.ClaudeFile, signinfile.Codex: signinfile.CodexFile}[s.Agent]
		if s.Agent == signinfile.GitHub {
			action = "wrote the github.com entry of ~/" + signinfile.GitHubFile
		}
	case protocol.SignInAdd:
		action = fmt.Sprintf("added as login %s, not shared", quoted(s.Login))
	case protocol.SignInSkip:
		action = "skipped: " + escapeInvisible(s.Reason)
	default:
		action = "failed: " + escapeInvisible(s.Reason)
	}
	if preview {
		action = map[string]string{
			protocol.SignInWrite: "would write" + strings.TrimPrefix(action, "wrote"),
			protocol.SignInAdd:   "would add" + strings.TrimPrefix(action, "added"),
			protocol.SignInSkip:  "would skip: " + escapeInvisible(s.Reason),
		}[s.Outcome]
	}
	if s.Moves && s.Outcome != protocol.SignInSkip && s.Outcome != protocol.SignInFailed {
		action += "; MOVES"
	}
	return fmt.Sprintf("%-8s %-10s %s  %s\n", s.Agent, visible(s.Login), visible(what), action)
}
