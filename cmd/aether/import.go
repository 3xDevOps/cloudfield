package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const importUsage = "cloudfield import <file> [--only <sections>] [--workspace <old=new>]... [--dry-run] [--yes]"

func init() {
	register(command{
		name:    "import",
		short:   "add the preferences and notes of an export file as yours, after a preview",
		usage:   importUsage,
		example: "cloudfield import cloudfield-export-2026-12-03.json --workspace api=backend",
		guides:  map[string]string{"import": "docs/privacy.md#portable-export"},
		flags:   true,
		run:     runImport,
	})
}

func runImport(args []string) error {
	fs := newFlagSet("import")
	only := fs.String("only", "", "the sections to import, comma-separated: "+strings.Join(portable.Sections, ", ")+"; default all")
	workspaces := kvFlag{}
	fs.Var(workspaces, "workspace", "import what the file has in workspace old into workspace new on this server, by name or id: old=new (repeatable)")
	dryRun := fs.Bool("dry-run", false, "print the preview and write nothing")
	yes := fs.Bool("yes", false, "import without asking, after printing the preview")
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		args = append(slices.Clone(args[1:]), args[0])
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: " + importUsage)
	}
	sections, err := onlySections(fs, *only)
	if err != nil {
		return err
	}
	info, err := os.Stat(fs.Arg(0))
	if err != nil {
		return err
	}
	if info.Size() > portable.MaxBytes {
		return fmt.Errorf("%s is %d bytes, over the %d-byte limit of an export file", fs.Arg(0), info.Size(), portable.MaxBytes)
	}
	content, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	p := protocol.MemberImportParams{Content: content, Only: sections, Workspaces: workspaces}
	return withControl(func(c *protocol.Client) error {
		return importFile(c, p, *dryRun, *yes, term.IsTerminal(int(os.Stdin.Fd())), os.Stdin, os.Stdout)
	})
}

// importFile prints the server's preview of p and, once confirmed, imports
// it and prints what happened.
func importFile(c *protocol.Client, p protocol.MemberImportParams, dryRun, yes, interactive bool, in io.Reader, out io.Writer) error {
	p.DryRun = true
	var preview protocol.MemberImportResult
	if err := c.Call(protocol.MethodMemberImport, p, &preview); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "from: exported %s, format %d, sha256 %s\n", preview.ExportedAt.Format(time.DateOnly), preview.Version, preview.SHA256)
	adds := printImport(out, preview, true)
	if adds == 0 || dryRun {
		_, _ = fmt.Fprintln(out, "nothing was imported")
		return nil
	}
	if !yes {
		if !interactive {
			return errors.New("--yes is required without a terminal, since cloudfield import adds these items as yours: cloudfield import --yes <file>; nothing was imported")
		}
		_, _ = fmt.Fprintf(out, "Import %s? [y/N]: ", counted(adds, "item"))
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New("cloudfield import: nothing was imported")
		}
	}
	p.DryRun = false
	var res protocol.MemberImportResult
	if err := c.Call(protocol.MethodMemberImport, p, &res); err != nil {
		return err
	}
	printImport(out, res, false)
	return nil
}

// printImport prints one line per item, as a preview or as done, and
// returns how many would be or were added.
func printImport(w io.Writer, res protocol.MemberImportResult, preview bool) int {
	labels := map[string]string{protocol.ImportAdd: "added", protocol.ImportSkip: "skipped: ", protocol.ImportLeave: "left out: "}
	if preview {
		labels = map[string]string{protocol.ImportAdd: "would add", protocol.ImportSkip: "would skip: ", protocol.ImportLeave: "would leave out: "}
	}
	adds, notes := 0, false
	for _, it := range res.Items {
		status, text := labels[it.Outcome]+it.Reason, it.Text
		note := strings.HasPrefix(it.Item, "note ")
		switch {
		case note:
			text = it.Kind + ": " + text
		case it.Workspace != "":
			text += " (in " + it.Workspace + ")"
		}
		if it.Outcome == protocol.ImportAdd {
			adds++
			notes = notes || note
			switch {
			case note && it.PinnedForMe && preview:
				status, text = status+" to "+it.Workspace, text+" (was pinned for you)"
			case note && it.PinnedForMe:
				status, text = status+" to "+it.Workspace, text+"; pin it again: cloudfield memory pin --workspace "+it.Workspace+" --me "+it.ID
			case note:
				status += " to " + it.Workspace
			case !it.Enabled:
				status += ", turned off"
			}
		}
		if it.Text == "" {
			text = ""
		}
		_, _ = fmt.Fprintln(w, strings.TrimRight(fmt.Sprintf("%-14s %-34s %s", it.Item, printable(status), printable(text)), " "))
	}
	for _, s := range res.LeftAlone {
		_, _ = fmt.Fprintf(w, "%-14s %s: this server does not read this section\n", "left alone", printable(s))
	}
	if notes && preview {
		_, _ = fmt.Fprintln(w, "Imported notes are yours, unpinned, and readable by everyone in their workspace.")
	}
	return adds
}
