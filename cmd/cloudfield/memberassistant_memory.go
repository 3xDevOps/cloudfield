package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const memberAssistantMemoryUsage = "usage: cloudfield member assistant memory pull [--private] <dir>\n" +
	"       cloudfield member assistant memory push [--yes] <dir>"

// memberAssistantMemory implements `cloudfield member assistant memory`:
// pull writes the member's memory as Markdown files into a new folder;
// push previews, then saves the folder's changes to it.
func memberAssistantMemory(args []string) error {
	if len(args) == 0 || (args[0] != "pull" && args[0] != "push") {
		return errors.New(named(memberAssistantMemoryUsage))
	}
	fset := newFlagSet("member assistant memory " + args[0])
	private := fset.Bool("private", false, "include your private notes")
	yes := fset.Bool("yes", false, "push without asking, after printing the preview")
	if err := fset.Parse(args[1:]); err != nil {
		return fmt.Errorf("%w\n%s", err, named(memberAssistantMemoryUsage))
	}
	if fset.NArg() != 1 || (args[0] == "pull" && *yes) || (args[0] == "push" && *private) {
		return errors.New(named(memberAssistantMemoryUsage))
	}
	dir := fset.Arg(0)
	if args[0] == "pull" {
		return withControl(func(c *protocol.Client) error { return memoryPull(c, dir, *private, os.Stdout) })
	}
	return withControl(func(c *protocol.Client) error {
		return memoryPush(c, dir, *yes, term.IsTerminal(int(os.Stdin.Fd())), stdin, os.Stdout)
	})
}

// memoryPull writes the export into dir, which must be absent or empty.
func memoryPull(c *protocol.Client, dir string, private bool, out io.Writer) error {
	if info, err := os.Lstat(filepath.Clean(dir)); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a link; pull into a new folder", dir)
	}
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case len(entries) > 0:
		return fmt.Errorf("%s is not empty; pull into a new folder", dir)
	}
	var res protocol.MemoryExportResult
	if err = c.Call(protocol.MethodMemoryExportFolder, protocol.MemoryExportParams{Private: private}, &res); err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, f := range res.Files {
		rel := filepath.FromSlash(f.Path)
		if !filepath.IsLocal(rel) || strings.Count(f.Path, "/") != 1 {
			return fmt.Errorf("the server sent %q, which is not a memory path", f.Path)
		}
		full := filepath.Join(dir, rel)
		if err = os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return err
		}
		file, oerr := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if oerr != nil {
			return oerr
		}
		_, err = io.WriteString(file, f.Content)
		if err = errors.Join(err, file.Close()); err != nil {
			return fmt.Errorf("write %s: %w", full, err)
		}
	}
	_, err = fmt.Fprintf(out, "wrote %s to %s\n", counted(len(res.Files), "file"), dir)
	return err
}

// readMemoryFolder reads every regular file under dir whose name, and
// whose folders' names, do not start with a dot.
func readMemoryFolder(dir string) ([]protocol.MemoryFile, error) {
	var files []protocol.MemoryFile
	size := 0
	tooBig := errors.New("a push takes at most 1,050 files and 4 MiB")
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != dir && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		content, err := io.ReadAll(io.LimitReader(f, protocol.MemoryPushMaxBytes+1))
		if err = errors.Join(err, f.Close()); err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		size += len(content)
		if len(files) >= protocol.MemoryPushMaxFiles || size > protocol.MemoryPushMaxBytes {
			return tooBig
		}
		files = append(files, protocol.MemoryFile{Path: filepath.ToSlash(rel), Content: string(content)})
		return nil
	})
	return files, err
}

// memoryPush prints the server's preview of dir and, once confirmed,
// pushes what the preview showed with its plan.
func memoryPush(c *protocol.Client, dir string, yes, interactive bool, in io.Reader, out io.Writer) error {
	files, err := readMemoryFolder(dir)
	if err != nil {
		return err
	}
	var preview protocol.MemoryPushResult
	if err = c.Call(protocol.MethodMemoryPush, protocol.MemoryPushParams{Files: files, DryRun: true}, &preview); err != nil {
		return err
	}
	n := pushCounts(preview.Items)
	if n[protocol.MemoryPushEdit]+n[protocol.MemoryPushNew]+n[protocol.MemoryPushRefused] == 0 {
		_, err = fmt.Fprintln(out, "Nothing changed: the folder matches your memory.")
		return err
	}
	if err = printPushPreview(out, preview.Items, n); err != nil {
		return err
	}
	if r := n[protocol.MemoryPushRefused]; r > 0 {
		verb := "are"
		if r == 1 {
			verb = "is"
		}
		return fmt.Errorf("%s %s refused; nothing was pushed", counted(r, "file"), verb)
	}
	if !yes {
		if !interactive {
			return errors.New(named("--yes is required without a terminal: run the same command again with --yes; nothing was pushed"))
		}
		_, _ = fmt.Fprint(out, "\nPush these changes? [y/N] ")
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New("nothing was pushed")
		}
	}
	var res protocol.MemoryPushResult
	if err = c.Call(protocol.MethodMemoryPush, protocol.MemoryPushParams{Files: files, Plan: preview.Plan}, &res); err != nil {
		return err
	}
	done := pushCounts(res.Items)
	line := "Pushed: " + counted(done[protocol.MemoryPushEdit], "edit") + " saved"
	switch added := done[protocol.MemoryPushNew]; added {
	case 0:
		line += "."
	case 1:
		line += ", 1 new entry kept apart. Review it in Settings → Memory → Quarantined."
	default:
		line += fmt.Sprintf(", %d new entries kept apart. Review them in Settings → Memory → Quarantined.", added)
	}
	_, err = fmt.Fprintln(out, line)
	return err
}

func pushCounts(items []protocol.MemoryPushItem) map[string]int {
	n := map[string]int{}
	for _, it := range items {
		n[it.Outcome]++
	}
	return n
}

// printPushPreview is a row per file that is not unchanged, the counts,
// then each edit's diff.
func printPushPreview(out io.Writer, items []protocol.MemoryPushItem, n map[string]int) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PATH\tOUTCOME\tDETAIL")
	for _, it := range items {
		detail := ""
		switch it.Outcome {
		case protocol.MemoryPushUnchanged:
			continue
		case protocol.MemoryPushEdit:
			detail = fmt.Sprintf("from version %d", it.From)
		case protocol.MemoryPushRefused:
			detail = printable(it.Reason)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", printable(it.Path), it.Outcome, detail)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "%d unchanged · %s · %d new · %d refused\n",
		n[protocol.MemoryPushUnchanged], counted(n[protocol.MemoryPushEdit], "edit"), n[protocol.MemoryPushNew], n[protocol.MemoryPushRefused])
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.Outcome == protocol.MemoryPushEdit {
			if _, err = fmt.Fprintf(out, "\n%s\n%s\n", printable(it.Path), printableLines(it.Patch)); err != nil {
				return err
			}
		}
	}
	return nil
}
