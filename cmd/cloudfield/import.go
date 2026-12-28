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
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const importUsage = "cloudfield import <file> [--only <sections>] [--workspace <old=new>]... [--leave-out <name>]... [--agent-files] [--agent-memory] [--overwrite] [--dry-run] [--yes]\n" +
	"cloudfield import --logins <file.age> [--dry-run] [--yes]"

func init() {
	register(command{
		name:    "import",
		short:   "add the preferences and notes of an export file as yours and write its environment recipe, or with --logins add a sign-ins file's Claude Code sign-ins as added logins, after a preview",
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
	logins := fs.Bool("logins", false, "the file is a sign-ins file from cloudfield export --logins: add each of its Claude Code sign-ins as an added login, its default one named imported, and save its Linear key if you have none; Codex and GitHub are signed in again here; asks for its passphrase at the terminal")
	overwrite := fs.Bool("overwrite", false, "replace an agent file or environment recipe that is already there and differs, if it still holds what the preview showed just before the write; a save after that check is lost; not with --logins")
	dryRun := fs.Bool("dry-run", false, "print the preview and write nothing")
	yes := fs.Bool("yes", false, "import without asking, after printing the preview")
	// The file may stand anywhere among the flags, so that adding --yes
	// to the end of any command this prints is the same command.
	var files []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		files, args = append(files, fs.Arg(0)), fs.Args()[1:]
	}
	if len(files) != 1 {
		return errors.New(named("usage: " + importUsage))
	}
	if *logins {
		if *only != "" || len(workspaces) > 0 || len(leaveOut) > 0 || *agentFiles || *agentMemory || *overwrite {
			return errors.New("--logins imports a sign-ins file alone and adds logins and a Linear key, nothing else; --only, --workspace, --leave-out, --agent-files, --agent-memory and --overwrite do not apply to it")
		}
		content, err := readSignInsFile(files[0])
		if err != nil {
			return err
		}
		return withControl(func(c *protocol.Client) error {
			return importSignIns(c, content, *dryRun, *yes, stdin, os.Stdout)
		})
	}
	sections, err := onlySections(fs, *only)
	if err != nil {
		return err
	}
	content, err := readExportFile(files[0])
	if err != nil {
		return err
	}
	p := protocol.MemberImportParams{Content: content, Only: sections, Workspaces: workspaces, LeaveOut: leaveOut,
		AgentFiles: *agentFiles, AgentMemory: *agentMemory, Overwrite: *overwrite, Recipe: true}
	return withControl(func(c *protocol.Client) error {
		return importFile(c, p, *dryRun, *yes, term.IsTerminal(int(os.Stdin.Fd())), stdin, os.Stdout)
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
	byID := map[string]bool{}
	for _, to := range p.Workspaces {
		byID[to] = true
	}
	shown, adds := renderImport(preview, true, byID)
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
			return errors.New(named("--yes is required without a terminal, since cloudfield import adds these items as yours: run the same command again with --yes; nothing was imported"))
		}
		_, _ = fmt.Fprintf(out, "Import %s? [y/N]: ", counted(adds, "item"))
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New(named("cloudfield import: nothing was imported"))
		}
	}
	p.DryRun, p.Plan = false, preview.Plan
	for _, it := range preview.Items {
		if it.Item == portable.SectionRecipe && it.Outcome == protocol.ImportAdd {
			p.RecipeSHA256 = it.SHA256
		}
	}
	var res protocol.MemberImportResult
	if err := c.Call(protocol.MethodMemberImport, p, &res); err != nil {
		return err
	}
	done, _ := renderImport(res, false, byID)
	_, err := io.WriteString(out, done)
	return err
}

// renderImport is one line per item, as a preview or as done, and how many
// would be or were added. Every text, cited file and workspace name is a
// quoted field, so no text can pass for another field: a note line reads
// `convention: "Use bun" files "web/package.json"`, a scoped preference
// `"Use tabs" in "api"`, an agent file `"~/.claude/CLAUDE.md" (22 bytes)`;
// a valid kind and "(scope member)" come from closed sets and print bare. A reason is server text that Go-quotes each
// file value it names, so it gets escapeInvisible alone, which doubles no
// backslash. An item whose workspace id is in byID, the person's
// --workspace targets, was mapped by id and also shows the id, since two
// workspaces may share a name. The status column is as wide as the widest
// status beside a text, so a long reason does not run into its text.
func renderImport(res protocol.MemberImportResult, preview bool, byID map[string]bool) (string, int) {
	labels := map[string]string{protocol.ImportAdd: "added", protocol.ImportSkip: "skipped: ", protocol.ImportLeave: "left out: "}
	if preview {
		labels = map[string]string{protocol.ImportAdd: "would add", protocol.ImportSkip: "would skip: ", protocol.ImportLeave: "would leave out: "}
	}
	var b strings.Builder
	adds, notes, files, memory := 0, false, false, false
	var rows [][3]string
	width := 34
	for _, it := range res.Items {
		status, text := labels[it.Outcome]+escapeInvisible(it.Reason), ""
		where := quoted(it.Workspace)
		if it.WorkspaceID != "" && byID[it.WorkspaceID] {
			where += " (" + it.WorkspaceID + ")"
		}
		note := strings.HasPrefix(it.Item, "note ")
		recipe := it.Item == portable.SectionRecipe && it.Path != ""
		switch {
		case recipe:
			text = fmt.Sprintf("~/%s (%d bytes)", protocol.EnvRecipePath, it.Size)
		case it.Path != "":
			text = fmt.Sprintf("%s (%d bytes)", quoted("~/"+it.Path), it.Size)
			if it.Memory {
				text += ", agent memory"
			}
		case it.Text == "":
		case note:
			text = noteKind(it.Kind)
			if it.Scope == protocol.MemoryScopeMember {
				text += " (scope member)"
			}
			text += ": " + quoted(it.Text)
			if len(it.Files) > 0 {
				var files strings.Builder
				files.WriteString(" files")
				for _, f := range it.Files {
					files.WriteString(" " + quoted(f))
				}
				text += files.String()
			}
		case it.Workspace != "":
			text = quoted(it.Text) + " in " + where
		default:
			text = quoted(it.Text)
		}
		if it.Outcome == protocol.ImportAdd {
			adds++
			notes = notes || note
			written := map[[2]bool]string{{true, false}: "would write", {true, true}: "would replace", {false, false}: "wrote", {false, true}: "replaced"}[[2]bool{preview, it.Replaces != ""}]
			switch {
			case recipe && preview:
				status, text = written, text+"; not run"
			case recipe:
				status, text = written, "~/"+protocol.EnvRecipePath+"; read it, then run it in "+cli.SelfCommand()+" terminal and "+cli.SelfCommand()+" env save"
			case it.Path != "":
				files, memory = true, memory || it.Memory
				status = written
			case note && it.PinnedForMe && preview:
				status, text = status+" to "+where, text+" (was pinned for you)"
			case note && it.PinnedForMe:
				status, text = status+" to "+where, text+"; pin it again: "+cli.SelfCommand()+" memory pin --workspace "+it.WorkspaceID+" --me "+it.ID
			case note:
				status += " to " + where
			case !it.Enabled:
				status += ", turned off"
			}
		}
		rows = append(rows, [3]string{it.Item, status, text})
		if text != "" {
			width = max(width, utf8.RuneCountInString(status))
		}
	}
	for _, r := range rows {
		if r[2] == "" {
			_, _ = fmt.Fprintf(&b, "%-14s %s\n", r[0], r[1])
		} else {
			_, _ = fmt.Fprintf(&b, "%-14s %-*s %s\n", r[0], width, r[1], r[2])
		}
	}
	for _, s := range res.LeftAlone {
		_, _ = fmt.Fprintf(&b, "%-14s %s: this server does not read this section\n", "left alone", quoted(s))
	}
	for range res.LeftAloneFlagged {
		_, _ = fmt.Fprintf(&b, "%-14s a section whose name the secret scanner flags: this server does not read this section\n", "left alone")
	}
	if notes && preview {
		b.WriteString("Imported notes are yours, unpinned, and readable by everyone in their workspace.\n")
	}
	if files && preview {
		b.WriteString("Agent files are instructions your agents read in later sessions, some in every session, and an agent can act on them without you asking, including running the shell commands a skill or command contains. Read them in the export file before you import. A subagent, skill or command whose frontmatter declares hooks, mcpServers, permissionMode, allowed-tools or initialPrompt is left out.\n")
	}
	if memory && preview {
		b.WriteString("Agent memory is notes an agent wrote, perhaps another person's agent; yours can read them and act on them in later sessions.\n")
	}
	return b.String(), adds
}

// noteKind is a note's kind bare when it is one memory.add takes, and
// quoted otherwise: the server checks it only for a note it would add.
func noteKind(kind string) string {
	switch kind {
	case protocol.MemoryKindDecision, protocol.MemoryKindConvention, protocol.MemoryKindGotcha, protocol.MemoryKindPreference:
		return kind
	}
	return quoted(kind)
}

// quoted is s as one field: visible, with each " escaped, between quotes.
func quoted(s string) string {
	return `"` + strings.ReplaceAll(visible(s), `"`, `\"`) + `"`
}

// visible renders s one-to-one, so no two texts preview the same: a
// backslash is doubled, so every escape escapeInvisible adds is unambiguous.
func visible(s string) string {
	return escapeInvisible(strings.ReplaceAll(s, `\`, `\\`))
}

// escapeInvisible prints a rune as itself only when a terminal draws it
// unmistakably, and everything else as an escape. Cf, the variation
// selectors and Other_Default_Ignorable together are Unicode's
// default-ignorable set. A server reason goes through it alone: each file
// value in it is already Go-quoted, its backslashes doubled.
func escapeInvisible(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == ' ' || unicode.IsGraphic(r) && !unicode.In(r, unicode.Zs, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point, unicode.Zl, unicode.Zp) && r != '\u2800':
			b.WriteRune(r)
		case r > 0xffff:
			_, _ = fmt.Fprintf(&b, "\\U%08x", r)
		default:
			_, _ = fmt.Fprintf(&b, "\\u%04x", r)
		}
	}
	return b.String()
}
