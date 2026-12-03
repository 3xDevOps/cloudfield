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
	"unicode"

	"golang.org/x/term"

	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const importUsage = "cloudfield import <file> [--only <sections>] [--workspace <old=new>]... [--leave-out <name>]... [--agent-files] [--agent-memory] [--overwrite] [--dry-run] [--yes]"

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
	var leaveOut stringList
	fs.Var(&leaveOut, "leave-out", "leave out every item the file has in this workspace, named exactly as the file names it (repeatable)")
	agentFiles := fs.Bool("agent-files", false, "write the file's agent files into your agents' directories in your home")
	agentMemory := fs.Bool("agent-memory", false, "write the file's agent memory into your agents' directories in your home")
	overwrite := fs.Bool("overwrite", false, "replace an agent file that is already there and differs, if it still holds what the preview showed just before the write")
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
	content, err := readExportFile(fs.Arg(0))
	if err != nil {
		return err
	}
	p := protocol.MemberImportParams{Content: content, Only: sections, Workspaces: workspaces, LeaveOut: leaveOut,
		AgentFiles: *agentFiles, AgentMemory: *agentMemory, Overwrite: *overwrite}
	return withControl(func(c *protocol.Client) error {
		return importFile(c, p, *dryRun, *yes, term.IsTerminal(int(os.Stdin.Fd())), os.Stdin, os.Stdout)
	})
}

// readExportFile reads a regular file of at most portable.MaxBytes,
// refusing anything else before it reads, so a FIFO cannot hang it.
func readExportFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	content, err := io.ReadAll(io.LimitReader(f, portable.MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(content) > portable.MaxBytes {
		return nil, fmt.Errorf("%s is over the %d-byte limit of an export file", path, portable.MaxBytes)
	}
	return content, nil
}

// importFile prints the server's preview of p and, once confirmed, imports
// what the preview showed and prints what happened. The write carries the
// preview's plan, which the server refuses if it no longer holds.
func importFile(c *protocol.Client, p protocol.MemberImportParams, dryRun, yes, interactive bool, in io.Reader, out io.Writer) error {
	p.DryRun = true
	var preview protocol.MemberImportResult
	if err := c.Call(protocol.MethodMemberImport, p, &preview); err != nil {
		return err
	}
	if (p.AgentFiles || p.AgentMemory) && slices.Contains(preview.LeftAlone, portable.SectionFiles) {
		return errors.New("the server does not read agent files; the server is older than this CLI, and an admin updates it with cloudfield server update; nothing was imported")
	}
	shown, adds := renderImport(preview, true)
	shown = fmt.Sprintf("from: exported %s, format %d, sha256 %s\n", preview.ExportedAt.Format(time.DateOnly), preview.Version, preview.SHA256) + shown
	if adds == 0 || dryRun {
		shown += "nothing was imported\n"
	}
	if _, err := io.WriteString(out, shown); err != nil {
		return fmt.Errorf("print the preview: %w; nothing was imported", err)
	}
	if adds == 0 || dryRun {
		return nil
	}
	if !yes {
		if !interactive {
			return errors.New("--yes is required without a terminal, since cloudfield import adds these items as yours: run the same command again with --yes; nothing was imported")
		}
		_, _ = fmt.Fprintf(out, "Import %s? [y/N]: ", counted(adds, "item"))
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New("cloudfield import: nothing was imported")
		}
	}
	p.DryRun, p.Plan = false, preview.Plan
	var res protocol.MemberImportResult
	if err := c.Call(protocol.MethodMemberImport, p, &res); err != nil {
		return err
	}
	done, _ := renderImport(res, false)
	_, err := io.WriteString(out, done)
	return err
}

// renderImport is one line per item, as a preview or as done, and how many
// would be or were added. Text from the file is shown with its controls
// blanked and its format characters, such as bidi overrides, escaped.
func renderImport(res protocol.MemberImportResult, preview bool) (string, int) {
	labels := map[string]string{protocol.ImportAdd: "added", protocol.ImportSkip: "skipped: ", protocol.ImportLeave: "left out: "}
	if preview {
		labels = map[string]string{protocol.ImportAdd: "would add", protocol.ImportSkip: "would skip: ", protocol.ImportLeave: "would leave out: "}
	}
	var b strings.Builder
	adds, notes, files, memory := 0, false, false, false
	for _, it := range res.Items {
		status, text := labels[it.Outcome]+it.Reason, it.Text
		note := strings.HasPrefix(it.Item, "note ")
		switch {
		case it.Path != "":
			text = fmt.Sprintf("~/%s (%d bytes)", it.Path, it.Size)
			if it.Memory {
				text += ", agent memory"
			}
		case it.Text == "":
		case note:
			scope := ""
			if it.Scope == protocol.MemoryScopeMember {
				scope = " (scope member)"
			}
			text = it.Kind + scope + ": " + text
			if len(it.Files) > 0 {
				text += " [files: " + strings.Join(it.Files, ", ") + "]"
			}
		case it.Workspace != "":
			text += " (in " + it.Workspace + ")"
		}
		if it.Outcome == protocol.ImportAdd {
			adds++
			notes = notes || note
			switch {
			case it.Path != "":
				files, memory = true, memory || it.Memory
				status = map[[2]bool]string{{true, false}: "would write", {true, true}: "would replace", {false, false}: "wrote", {false, true}: "replaced"}[[2]bool{preview, it.Replaces != ""}]
			case note && it.PinnedForMe && preview:
				status, text = status+" to "+it.Workspace, text+" (was pinned for you)"
			case note && it.PinnedForMe:
				status, text = status+" to "+it.Workspace, text+"; pin it again: cloudfield memory pin --workspace "+it.WorkspaceID+" --me "+it.ID
			case note:
				status += " to " + it.Workspace
			case !it.Enabled:
				status += ", turned off"
			}
		}
		b.WriteString(strings.TrimRight(fmt.Sprintf("%-14s %-34s %s", it.Item, visible(status), visible(text)), " ") + "\n")
	}
	for _, s := range res.LeftAlone {
		_, _ = fmt.Fprintf(&b, "%-14s %s: this server does not read this section\n", "left alone", visible(s))
	}
	if notes && preview {
		b.WriteString("Imported notes are yours, unpinned, and readable by everyone in their workspace.\n")
	}
	if files && preview {
		b.WriteString("CLAUDE.md, rules without paths frontmatter, and the first non-empty of AGENTS.override.md and AGENTS.md load into every later session as your own instructions; MEMORY.md, up to its first 200 lines or 25KB, loads into every later session for its project while auto memory is on; the other files load when they apply, and a skill or command can run shell commands then. Read them in the export file first.\n")
	}
	if memory && preview {
		b.WriteString("Agent memory is notes an agent wrote, perhaps another person's agent; yours reads MEMORY.md at the start of later sessions for that project while auto memory is on, and the other notes when it needs them.\n")
	}
	return b.String(), adds
}

// visible is printable with every code point a terminal draws as nothing
// shown as an escape, so the text reads as it is stored. Cf, the variation
// selectors and Other_Default_Ignorable together are Unicode's
// default-ignorable set.
func visible(s string) string {
	var b strings.Builder
	for _, r := range printable(s) {
		switch {
		case !unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point, unicode.Zl, unicode.Zp) && r != '\u2800':
			b.WriteRune(r)
		case r > 0xffff:
			_, _ = fmt.Fprintf(&b, "\\U%08x", r)
		default:
			_, _ = fmt.Fprintf(&b, "\\u%04x", r)
		}
	}
	return b.String()
}
