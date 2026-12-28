package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const exportUsage = "cloudfield export [--out <file>] [--only <sections>] [--agent-files] [--agent-memory] [--logins] [--dry-run]"

func init() {
	register(command{
		name:    "export",
		short:   "a portable file of your preferences, notes, environment recipe and, on request, agent files and encrypted sign-ins; not a full copy of your data",
		usage:   exportUsage,
		example: "cloudfield export --only notes --out notes.json",
		guides:  map[string]string{"export": "docs/privacy.md#portable-export"},
		flags:   true,
		run:     runExport,
	})
}

func runExport(args []string) error {
	fs := newFlagSet("export")
	out := fs.String("out", "", "the file to write, never replaced; default cloudfield-export-<YYYY-MM-DD>.json in the current directory")
	only := fs.String("only", "", "the sections to include, comma-separated: "+strings.Join(portable.Sections, ", ")+"; default all")
	agentFiles := fs.Bool("agent-files", false, "add your agents' instruction files, commands, subagents and skills, from a fixed allow list")
	agentMemory := fs.Bool("agent-memory", false, "add your agents' own memory files, which can quote repositories and teammates")
	logins := fs.Bool("logins", false, "also write your sign-ins to cloudfield-logins-<YYYY-MM-DD>.age beside the file, encrypted with a passphrase you give at the terminal")
	dryRun := fs.Bool("dry-run", false, "print what the file would hold and write nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(named("usage: " + exportUsage))
	}
	path := cmp.Or(*out, "cloudfield-export-"+time.Now().Format(time.DateOnly)+".json")
	sections, err := onlySections(fs, *only)
	if err != nil {
		return err
	}
	p := protocol.MemberExportParams{Only: sections, AgentFiles: *agentFiles, AgentMemory: *agentMemory, DryRun: *dryRun, Recipe: true}
	return withControl(func(c *protocol.Client) error {
		if *logins {
			return exportWithSignIns(c, os.Stdout, os.Stderr, path, p)
		}
		return export(c, os.Stdout, path, p)
	})
}

// onlySections is the sections --only names, none when it was not given.
func onlySections(fs *flag.FlagSet, only string) ([]string, error) {
	var sections []string
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "only" {
			for _, s := range strings.Split(only, ",") {
				sections = append(sections, strings.TrimSpace(s))
			}
		}
	})
	if slices.Contains(sections, "") {
		return nil, errors.New("--only names no section; give " + strings.Join(portable.Sections, ", ") + ", or leave it out for all")
	}
	return sections, nil
}

// export asks the server for the caller's file and writes it to path,
// refusing to replace anything there.
func export(c *protocol.Client, w io.Writer, path string, p protocol.MemberExportParams) error {
	dryRun := p.DryRun
	if _, err := os.Lstat(path); err == nil && !dryRun {
		return fmt.Errorf("%s already exists; name another file with --out", path)
	}
	var res protocol.MemberExportResult
	if err := c.Call(protocol.MethodMemberExport, p, &res); err != nil {
		return err
	}
	if (p.AgentFiles || p.AgentMemory) && !slices.Contains(res.Sections, portable.SectionFiles) {
		return errors.New("the server sent no agent files; the server is older than this CLI, and an admin updates it with cloudfield server update; nothing was written")
	}
	line := func(label, value string) { _, _ = fmt.Fprintf(w, "%-21s%s\n", label, value) }
	if slices.Contains(res.Sections, portable.SectionPreferences) {
		line("preferences", fmt.Sprint(res.Preferences))
	}
	if slices.Contains(res.Sections, portable.SectionNotes) {
		where := ""
		if res.Notes > 0 {
			where = " in " + counted(res.NoteWorkspaces, "workspace")
		}
		line("notes", fmt.Sprintf("%d%s (typed by you)", res.Notes, where))
	}
	recipeLeftOut := slices.ContainsFunc(res.LeftOut, func(l portable.LeftOut) bool { return l.Item == "~/"+protocol.EnvRecipePath })
	switch {
	case res.Recipe != nil:
		line("environment recipe", fmt.Sprintf("1 script, %d bytes", res.Recipe.Size))
	case slices.Contains(res.Sections, portable.SectionRecipe) && !recipeLeftOut:
		line("environment recipe", "none: no ~/"+protocol.EnvRecipePath+"; "+cli.SelfCommand()+" env draft writes one")
	}
	for _, f := range res.Files {
		label := "agent file"
		if f.Memory {
			label = "agent memory"
		}
		line(label, fmt.Sprintf("%s (%d bytes)", visible(f.Label), f.Size))
	}
	var notAsked, flags []string
	if !p.AgentFiles {
		notAsked, flags = append(notAsked, "agent files"), append(flags, "--agent-files")
	}
	if !p.AgentMemory {
		notAsked, flags = append(notAsked, "agent memory"), append(flags, "--agent-memory")
	}
	if len(notAsked) > 0 {
		line("left out", strings.Join(notAsked, ", ")+" (add "+strings.Join(flags, ", ")+")")
	}
	if p.AgentMemory {
		_, _ = fmt.Fprintln(w, "Agent memory can quote repositories and teammates; read the file before you hand it to anyone.")
	}
	secrets := 0
	for _, l := range res.LeftOut {
		line("left out", visible(l.Item+": "+l.Reason))
		if l.Secret() {
			secrets++
		}
	}
	line("never included", strings.Join(res.NeverIncluded, ", "))
	line("secret scan", fmt.Sprintf("%s: %s left out", strings.TrimSpace(res.Scan.Scanner+" "+res.Scan.Version), counted(secrets, "item")))
	if dryRun {
		_, _ = fmt.Fprintf(w, "would write %s (%d bytes); --dry-run wrote nothing\n", path, res.Size)
		return nil
	}
	sum := sha256.Sum256(res.Content)
	if got := hex.EncodeToString(sum[:]); got != res.SHA256 {
		return fmt.Errorf("the file arrived damaged: its sha256 is %s, the server sent %s; nothing was written", got, res.SHA256)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s already exists; name another file with --out", path)
	}
	if err != nil {
		return err
	}
	_, err = f.Write(res.Content)
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(fmt.Errorf("write %s: %w", path, err), os.Remove(path))
	}
	_, _ = fmt.Fprintf(w, "wrote %s (%d bytes)\nsha256 %s\n", path, len(res.Content), res.SHA256)
	return nil
}

func counted(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
