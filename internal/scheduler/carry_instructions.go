package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A carried home holds a read-only copy of the member's instructions to
// its agent, made at each start: only text files on the allow list, each
// passing the export's screen, none executable.
const (
	carriedInstructionsPrefix = "instructions-"
	// carriedDeveloperFile is the file of a copy holding the Codex
	// developer_instructions it kept; no slot mounts it.
	carriedDeveloperFile = "developer_instructions"
	// carriedArgumentNote marks a copy whose start published the note that
	// its developer_instructions exceed a command-line argument.
	carriedArgumentNote = "argument-note"
	// maxInstructionEntries bounds the directory entries one copy reads.
	maxInstructionEntries = 4096
	// maxNamedLeftOut bounds the paths a timeline note names.
	maxNamedLeftOut = 20
	// maxArgBytes is Linux's limit on one command-line argument, its NUL
	// included (MAX_ARG_STRLEN).
	maxArgBytes = 32 * 4096
)

// instructionSlot is a pattern, as portable.Slot's, of instruction files
// under the home-relative directory root.
type instructionSlot struct{ root, pattern string }

// mount is the home-relative path a carried home mounts for the slot's
// files: the file of a fixed name, the directory of a pattern's first part,
// or root for a pattern of one part.
func (s instructionSlot) mount() string {
	first, _, nested := strings.Cut(s.pattern, "/")
	if !nested && strings.Contains(first, "*") {
		return s.root
	}
	return path.Join(s.root, first)
}

// moreInstructionSlots are instruction files of agents the export's list
// does not name, each from the agent's own documentation:
// opencode.ai/docs/rules, github.com/google-gemini/gemini-cli
// docs/cli/gemini-md.md and antigravity.google/docs/rules-workflows.
var moreInstructionSlots = map[string][]instructionSlot{
	"opencode":    {{".config/opencode", "AGENTS.md"}},
	"gemini":      {{".gemini", "GEMINI.md"}},
	"antigravity": {{".gemini", "AGENTS.md"}, {".gemini", "GEMINI.md"}, {".gemini/config/rules", "*.md"}},
}

// instructionSlots are the instruction files of profile's agent a carried
// home holds: the export's allow list without the agent's own memory, and
// moreInstructionSlots.
func instructionSlots(profile harness.Profile) []instructionSlot {
	var slots []instructionSlot
	for _, s := range portable.Slots {
		if s.Agent == profile.Name && !s.Memory {
			slots = append(slots, instructionSlot{root: harness.HomeRelative(profile.LocalRoot), pattern: s.Pattern})
		}
	}
	return append(slots, moreInstructionSlots[profile.Name]...)
}

// instructionCopy reads the files of a snapshot from the member home,
// every directory and file opened pinned beneath it.
type instructionCopy struct {
	ctx   context.Context
	agent string
	// files holds each file kept, by home-relative path, and mounts the
	// path its slot mounts.
	files   map[string][]byte
	mounts  map[string]bool
	left    []string
	bytes   int
	entries int
	// developer is the Codex developer_instructions kept.
	developer string
}

// leave names full, a home-relative path of slot, as left out for why;
// a path the secret scanner flags is named by its slot's pattern.
func (c *instructionCopy) leave(slot instructionSlot, full, why string) {
	label := "~/" + full
	if portable.Secret(full+"\n"+strings.ReplaceAll(full, "/", "\n")) != "" {
		label = "~/" + path.Join(slot.root, slot.pattern)
	}
	c.left = append(c.left, label+" ("+why+")")
}

// openWhy is the note for a path of the member home that cannot be opened.
func openWhy(err error) string {
	if errors.Is(err, rootfs.ErrWrongType) {
		return "a symlink or a file of another kind, not followed"
	}
	return "could not be read"
}

func (c *instructionCopy) copySlot(home *os.Root, slot instructionSlot) error {
	dir, err := rootfs.OpenRoot(home, slot.root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		c.leave(slot, slot.root, openWhy(err))
		return nil
	}
	defer func() { _ = dir.Close() }()
	return c.walk(dir, slot, "", strings.Split(slot.pattern, "/"))
}

// walk copies what rest matches in dir, the directory rel of slot.
func (c *instructionCopy) walk(dir *os.Root, slot instructionSlot, rel string, rest []string) error {
	at := path.Join(slot.root, rel)
	if c.entries >= maxInstructionEntries {
		c.leave(slot, path.Join(at, path.Join(rest...)), "not read: the copy reads at most "+strconv.Itoa(maxInstructionEntries)+" entries")
		return nil
	}
	f, err := dir.Open(".")
	if err != nil {
		c.leave(slot, at, "could not be read")
		return nil
	}
	// A directory is read whole or not at all, so what the copy keeps does
	// not depend on the order the directory lists its entries in.
	room := maxInstructionEntries - c.entries
	var entries []fs.DirEntry
	for len(entries) <= room {
		batch, readErr := f.ReadDir(min(256, room+1-len(entries)))
		entries = append(entries, batch...)
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = f.Close()
			c.leave(slot, at, "could not be read")
			return nil
		}
	}
	_ = f.Close()
	if len(entries) > room {
		c.entries = maxInstructionEntries
		c.leave(slot, at, "not read: the copy reads at most "+strconv.Itoa(maxInstructionEntries)+" entries")
		return nil
	}
	c.entries += len(entries)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	last := len(rest) == 1
	for _, e := range entries {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		name := path.Join(rel, e.Name())
		switch {
		case !portable.MatchName(rest[0], e.Name()):
		case e.Type()&fs.ModeSymlink != 0:
			c.leave(slot, path.Join(slot.root, name), "symlink, not followed")
		case e.IsDir() && !last:
			sub, openErr := rootfs.OpenRoot(dir, e.Name())
			if openErr != nil {
				if !errors.Is(openErr, fs.ErrNotExist) {
					c.leave(slot, path.Join(slot.root, name), openWhy(openErr))
				}
				continue
			}
			err := c.walk(sub, slot, name, rest[1:])
			_ = sub.Close()
			if err != nil {
				return err
			}
		case !last || e.IsDir():
		case e.Type().IsRegular():
			c.read(dir, slot, e.Name(), name)
		default:
			c.leave(slot, path.Join(slot.root, name), "not a regular file")
		}
	}
	return nil
}

// read keeps the file leaf of dir, rel under slot's root, unless it is
// over a limit, cannot be read, has a second name or fails the export's
// screen.
func (c *instructionCopy) read(dir *os.Root, slot instructionSlot, leaf, rel string) {
	full := path.Join(slot.root, rel)
	f, err := rootfs.Open(dir, leaf)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.leave(slot, full, openWhy(err))
		}
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	var why string
	switch {
	case err != nil:
		why = "could not be read"
	case hasSecondName(info):
		why = "it has a second name"
	case info.Size() > portable.MaxAgentFileBytes:
		why = "over the 256 KiB limit"
	case c.bytes+int(info.Size()) > portable.MaxBytes:
		why = "over the 4 MiB limit of the copy"
	}
	if why != "" {
		c.leave(slot, full, why)
		return
	}
	content, err := io.ReadAll(io.LimitReader(f, portable.MaxAgentFileBytes+1))
	a := portable.NewAgentFile(c.agent, rel, content)
	switch {
	case err != nil:
		why = "could not be read"
	case len(content) > portable.MaxAgentFileBytes:
		why = "over the 256 KiB limit"
	case c.bytes+len(content) > portable.MaxBytes:
		why = "over the 4 MiB limit of the copy"
	case portable.Binary(content):
		why = "binary file"
	case runsCommands(string(content)):
		why = "its text runs a shell command when loaded"
	default:
		why = cmp.Or(a.Secret(), a.Frontmatter())
	}
	if why != "" {
		c.leave(slot, full, why)
		return
	}
	c.files[full] = content
	c.mounts[slot.mount()] = true
	c.bytes += len(content)
}

func hasSecondName(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}

// runsCommands reports whether text holds a shell command Claude Code runs
// as it loads a skill or command: !`command` inline, or a block opened
// with ```!. Either is matched anywhere in the text, so no prefix, longer
// fence or position hides one.
func runsCommands(text string) bool {
	return strings.Contains(text, "!`") || strings.Contains(text, "```!")
}

// configured reads the developer_instructions of the TOML file rel of
// home, as a carried session holds them: none when the file cannot be
// read or parsed, or the value fails the screen, each named in the note.
func (c *instructionCopy) configured(home *os.Root, rel string) {
	label := "developer_instructions in ~/" + rel
	f, err := rootfs.Open(home, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		c.left = append(c.left, label+" ("+openWhy(err)+")")
		return
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	var value string
	if err == nil && len(data) <= maxSettingsBytes {
		value, err = harness.ConfiguredInstructions(data)
	}
	why := ""
	switch {
	case err != nil:
		why = "could not be read"
	case len(data) > maxSettingsBytes:
		why = "its file is larger than 1 MiB"
	default:
		why = carriedTextReason(value)
	}
	if why != "" {
		c.left = append(c.left, label+" ("+why+")")
		return
	}
	c.developer = value
}

// carriedInstructionMounts copies the instruction files of profile's agent
// in the member home at homePath into a new snapshot under run's scratch
// directory, in place of any earlier one, and mounts what its slots mount
// read-only under the sandbox home. Codex's developer_instructions go into
// the snapshot and into the session's own ~/.codex/config.toml, which each
// start writes anew to hold nothing else. It returns what it left out, each as
// "~/<path> (<reason>)". Only an error writing the snapshot fails it.
func (s *Scheduler) carriedInstructionMounts(ctx context.Context, run domain.RunID, homePath, home string, profile harness.Profile) ([]runtime.Mount, []string, error) {
	slots := instructionSlots(profile)
	if len(slots) == 0 && profile.InstructionsConfig == "" || homePath == "" {
		return nil, nil, nil
	}
	c := &instructionCopy{ctx: ctx, agent: profile.Name, files: map[string][]byte{}, mounts: map[string]bool{}}
	root, err := os.OpenRoot(homePath)
	if err != nil {
		return nil, nil, fmt.Errorf("scheduler: open the member home: %w", err)
	}
	defer func() { _ = root.Close() }()
	for _, slot := range slots {
		if err = c.copySlot(root, slot); err != nil {
			return nil, nil, fmt.Errorf("scheduler: read the member's instructions: %w", err)
		}
	}
	if profile.InstructionsConfig != "" {
		c.configured(root, profile.InstructionsConfig)
	}
	runDir := filepath.Join(s.scratchRoot(), string(run))
	if err = os.MkdirAll(runDir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("scheduler: create the session's scratch directory: %w", err)
	}
	entries, err := os.ReadDir(runDir)
	if err != nil {
		return nil, nil, fmt.Errorf("scheduler: read the session's scratch directory: %w", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), carriedInstructionsPrefix) {
			if err = os.RemoveAll(filepath.Join(runDir, e.Name())); err != nil {
				return nil, nil, fmt.Errorf("scheduler: remove an earlier copy of the member's instructions: %w", err)
			}
		}
	}
	dir := filepath.Join(runDir, carriedInstructionsPrefix+strconv.FormatInt(time.Now().UnixNano(), 10))
	files := maps.Clone(c.files)
	if c.developer != "" {
		files[carriedDeveloperFile] = []byte(c.developer)
	}
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("scheduler: copy the member's instructions: %w", err)
	}
	for full, content := range files {
		host := filepath.Join(dir, filepath.FromSlash(full))
		if err = os.MkdirAll(filepath.Dir(host), 0o755); err != nil {
			return nil, nil, fmt.Errorf("scheduler: copy the member's instructions: %w", err)
		}
		if err = os.WriteFile(host, content, 0o444); err != nil {
			return nil, nil, fmt.Errorf("scheduler: copy the member's instructions: %w", err)
		}
		if err = os.Chmod(host, 0o444); err != nil {
			return nil, nil, fmt.Errorf("scheduler: copy the member's instructions: %w", err)
		}
	}
	var mounts []runtime.Mount
	for _, rel := range slices.Sorted(maps.Keys(c.mounts)) {
		mounts = append(mounts, runtime.Mount{HostPath: filepath.Join(dir, filepath.FromSlash(rel)), ContainerPath: path.Join(home, rel), ReadOnly: true})
	}
	if profile.InstructionsConfig != "" {
		if err = s.carriedConfigFile(run, profile.InstructionsConfig, c.developer); err != nil {
			return nil, nil, err
		}
	}
	return mounts, c.left, nil
}

// carriedConfigFile regenerates the TOML file rel in run's carried upper
// layer to hold only developer, or removes it when developer is empty.
// Codex writes to its config.toml as it runs, by renaming a new file over
// it, so the session gets its own writable file rather than a mount.
func (s *Scheduler) carriedConfigFile(run domain.RunID, rel, developer string) error {
	out, err := toml.Marshal(struct {
		DeveloperInstructions string `toml:"developer_instructions"`
	}{developer})
	if err != nil {
		return fmt.Errorf("scheduler: write the carried session's ~/%s: %w", rel, err)
	}
	upper, err := os.OpenRoot(filepath.Join(s.scratchRoot(), string(run), carriedUpperName, "upper"))
	if err != nil {
		return fmt.Errorf("scheduler: open the carried session's home layer: %w", err)
	}
	defer func() { _ = upper.Close() }()
	dir := "."
	for _, part := range strings.Split(path.Dir(rel), "/") {
		dir = path.Join(dir, part)
		info, statErr := upper.Lstat(dir)
		if statErr == nil && !info.IsDir() {
			statErr = upper.Remove(dir)
			if statErr == nil {
				statErr = fs.ErrNotExist
			}
		}
		if errors.Is(statErr, fs.ErrNotExist) {
			if developer == "" {
				return nil
			}
			statErr = upper.Mkdir(dir, 0o755)
		}
		if statErr != nil {
			return fmt.Errorf("scheduler: create the carried session's ~/%s: %w", dir, statErr)
		}
	}
	parent, err := rootfs.OpenRoot(upper, path.Dir(rel))
	if err != nil {
		return fmt.Errorf("scheduler: open the carried session's ~/%s: %w", path.Dir(rel), err)
	}
	defer func() { _ = parent.Close() }()
	if err = parent.RemoveAll(path.Base(rel)); err != nil {
		return fmt.Errorf("scheduler: remove the carried session's ~/%s: %w", rel, err)
	}
	if developer == "" {
		return nil
	}
	f, err := parent.OpenFile(path.Base(rel), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("scheduler: write the carried session's ~/%s: %w", rel, err)
	}
	_, err = f.Write(out)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("scheduler: write the carried session's ~/%s: %w", rel, err)
	}
	return nil
}

// carriedCopy is the directory of the copy run's latest carried start
// made, or "".
func (s *Scheduler) carriedCopy(run domain.RunID) (string, error) {
	runDir := filepath.Join(s.scratchRoot(), string(run))
	entries, err := os.ReadDir(runDir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the session's scratch directory: %w", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), carriedInstructionsPrefix) {
			return filepath.Join(runDir, e.Name()), nil
		}
	}
	return "", nil
}

// carriedDeveloperInstructions are the Codex developer_instructions the
// copy of run's latest carried start kept, or "".
func (s *Scheduler) carriedDeveloperInstructions(run domain.RunID) (string, error) {
	dir, err := s.carriedCopy(run)
	if err != nil || dir == "" {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(dir, carriedDeveloperFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the carried session's developer_instructions: %w", err)
	}
	return string(data), nil
}

// firstCarriedNote reports whether the note name is not yet written for
// the copy of run's latest carried start, and marks it written: a note
// published once per start.
func (s *Scheduler) firstCarriedNote(run domain.RunID, name string) (bool, error) {
	dir, err := s.carriedCopy(run)
	if err != nil || dir == "" {
		return false, err
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("mark a note of the carried session: %w", err)
	}
	return true, f.Close()
}

// carriedTextReason is why instruction text outside the allow list's
// files, such as Codex's developer_instructions, is left out of a carried
// session, or "": the limits and screen of an instruction file.
func carriedTextReason(text string) string {
	switch {
	case len(text) > portable.MaxAgentFileBytes:
		return "over the 256 KiB limit"
	case portable.Binary([]byte(text)):
		return "binary file"
	}
	return portable.Secret(text)
}

// instructionsNote is the timeline note a carried start writes when it
// left instruction files out of the session's home; it names at most
// maxNamedLeftOut of them.
func instructionsNote(left []string) string {
	named, more := left, ""
	if len(left) > maxNamedLeftOut {
		named = left[:maxNamedLeftOut]
		more = "; and " + strconv.Itoa(len(left)-maxNamedLeftOut) + " more"
	}
	return "Left out of the copy of your instructions in this carried session's home: " + strings.Join(named, "; ") + more + "."
}
