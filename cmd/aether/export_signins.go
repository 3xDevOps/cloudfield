package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
)

// readHidden reads a line from the terminal fd without echo.
var readHidden = term.ReadPassword

// readPassphrase reads a line from the terminal without echo, prompting on
// stderr. It refuses unless stdin and stderr are both terminals, so a script
// cannot feed it and a made passphrase, shown on stderr, never lands in a
// file or a pipe.
var readPassphrase = func(prompt string) (string, error) {
	var not []string
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		not = append(not, "stdin")
	}
	if !term.IsTerminal(int(os.Stderr.Fd())) {
		not = append(not, "stderr")
	}
	if len(not) > 0 {
		return "", fmt.Errorf("--logins reads the passphrase only on a terminal, where an export also shows one it made, so stdin and stderr must both be terminals; not a terminal: %s", strings.Join(not, ", "))
	}
	fd := int(os.Stdin.Fd())
	if _, err := fmt.Fprint(os.Stderr, prompt); err != nil {
		return "", fmt.Errorf("show the passphrase prompt: %w", err)
	}
	raw, err := readHidden(fd)
	_, _ = fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("read the passphrase: %w", err)
	}
	return string(raw), nil
}

const signInsConsequences = `MOVES: the vendor replaces this login at each refresh, so it works on one
server at a time. Stop using it here before you use it there. Import soon:
once a session here refreshes it, the copy in the file is dead.
Cloudfield cannot check whose account a subscription login is. If a teammate
typed /login in a session on your shared account, it is theirs.
`

// exportWithSignIns is export followed by the caller's sign-ins, encrypted
// with a passphrase from the terminal, in a second file beside path. It
// shows what the sign-ins file holds before it asks for the passphrase.
func exportWithSignIns(c *protocol.Client, w, tty io.Writer, path string, p protocol.MemberExportParams) error {
	sealed := filepath.Join(filepath.Dir(path), "cloudfield-logins-"+time.Now().Format(time.DateOnly)+".age")
	// Windows, macOS and a casefolded Linux directory take names without
	// case.
	if strings.EqualFold(filepath.Base(path), filepath.Base(sealed)) {
		return fmt.Errorf("--out %s is the name the sign-ins file takes; choose another; nothing was written", path)
	}
	if _, err := os.Lstat(sealed); err == nil && !p.DryRun {
		return fmt.Errorf("%s already exists; move it away first", sealed)
	}
	var preview protocol.MemberSignInsExportResult
	if err := c.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{DryRun: true}, &preview); err != nil {
		return err
	}
	printSignIns(w, preview)
	if p.DryRun {
		if err := export(c, w, path, p); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(w, "would write %s, encrypted; --dry-run wrote nothing\n", sealed)
		return nil
	}
	if len(preview.SignIns) == 0 {
		return errors.New("you have no sign-in to export; nothing was written")
	}
	pass, err := signInsPassphrase(tty)
	if err != nil {
		return err
	}
	if err = export(c, w, path, p); err != nil {
		return err
	}
	var res protocol.MemberSignInsExportResult
	if err = c.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{Passphrase: pass, Inventory: preview.Inventory}, &res); err != nil {
		return fmt.Errorf("%w; %s was written, the sign-ins file was not", err, path)
	}
	sum := sha256.Sum256(res.Content)
	if got := hex.EncodeToString(sum[:]); got != res.SHA256 {
		return fmt.Errorf("the sign-ins file arrived damaged: its sha256 is %s, the server sent %s; it was not written", got, res.SHA256)
	}
	f, err := os.OpenFile(sealed, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s already exists; move it away first", sealed)
	}
	if err != nil {
		return err
	}
	_, err = f.Write(res.Content)
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(fmt.Errorf("write %s: %w", sealed, err), os.Remove(sealed))
	}
	_, _ = fmt.Fprintf(w, "wrote %s (%d bytes), encrypted; age -d opens it too\nsha256 %s  %s\n", sealed, len(res.Content), res.SHA256, filepath.Base(sealed))
	if res.SlackError != "" {
		_, _ = fmt.Fprintln(w, "slack notice failed: "+visible(res.SlackError))
	}
	if res.PanelError != "" {
		_, _ = fmt.Fprintln(w, "assistant panel notice failed: "+visible(res.PanelError))
	}
	return nil
}

// printSignIns lists what a sign-ins file holds and what it costs.
func printSignIns(w io.Writer, res protocol.MemberSignInsExportResult) {
	_, _ = fmt.Fprint(w, "This writes your sign-ins to a second file, encrypted with a passphrase.\n"+
		"Anyone with that file and the passphrase can act as you at these services:\n")
	for _, s := range res.SignIns {
		what := s.Kind
		if s.Account != "" {
			what += ", " + s.Account
		}
		how := "copy"
		if s.Moves {
			how = "MOVES"
		}
		_, _ = fmt.Fprintf(w, "  %-8s %-10s %s  %s\n", s.Agent, visible(s.Login), visible(what), how)
		if s.Dropped > 0 {
			_, _ = fmt.Fprintf(w, "  %-8s %-10s %s of its file left out, never copied\n", "", "", counted(s.Dropped, "other field"))
		}
	}
	if len(res.SignIns) == 0 {
		_, _ = fmt.Fprintln(w, "  none")
	}
	for _, l := range res.LeftOut {
		_, _ = fmt.Fprintf(w, "%-17s%s\n", "left out", visible(l.Item+": "+l.Reason))
	}
	_, _ = fmt.Fprintf(w, "%-17s%s\n", "never included", strings.Join(res.NeverIncluded, ", "))
	_, _ = fmt.Fprint(w, signInsConsequences)
}

// signInsPassphrase asks for a passphrase, twice, or makes one when the
// answer is empty, and shows a made one on tty once.
func signInsPassphrase(tty io.Writer) (string, error) {
	pass, err := readPassphrase("Passphrase (input hidden; Enter makes one for you): ")
	if err != nil {
		return "", err
	}
	if pass == "" {
		pass = signinfile.Passphrase()
		if _, err = fmt.Fprintln(tty, "passphrase: "+pass); err != nil {
			return "", fmt.Errorf("show the made passphrase: %w; nothing was written", err)
		}
	} else {
		if !utf8.ValidString(pass) {
			return "", errors.New("the passphrase is not valid UTF-8, so the file would be sealed with another one; type it in a UTF-8 terminal or press Enter to have one made; nothing was written")
		}
		if utf8.RuneCountInString(pass) < signinfile.MinPassphrase {
			return "", fmt.Errorf("a passphrase you type needs at least %d characters, a floor that does not stop guessing on a stolen file; press Enter to have one made; nothing was written", signinfile.MinPassphrase)
		}
		var again string
		again, err = readPassphrase("Again (input hidden): ")
		if err != nil {
			return "", err
		}
		if again != pass {
			return "", errors.New("the two passphrases differ; nothing was written")
		}
	}
	if _, err = fmt.Fprintln(tty, "Write it down. Without it the file cannot be opened, by you or by Cloudfield."); err != nil {
		return "", fmt.Errorf("show the passphrase warning: %w; nothing was written", err)
	}
	return pass, nil
}
