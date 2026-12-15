package scheduler

import (
	"cmp"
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

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A carried home holds a read-only copy of the member's instructions to
// its agent, made at each start: only text files on the allow list, each
// passing the export's screen, none executable.
const carriedInstructionsPrefix = "instructions-"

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

// instructionCopy reads the files of a snapshot from the member home.
type instructionCopy struct {
	home  *os.Root
	agent string
	// files holds each file kept, by home-relative path, and mounts the
	// path its slot mounts.
	files  map[string][]byte
	mounts map[string]bool
	left   []string
	bytes  int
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

func (c *instructionCopy) walk(slot instructionSlot, rel string, rest []string) error {
	dir := path.Join(slot.root, rel)
	info, err := c.home.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case info.Mode()&fs.ModeSymlink != 0:
		c.leave(slot, dir, "symlink, not followed")
		return nil
	case !info.IsDir():
		return nil
	}
	f, err := c.home.Open(dir)
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return err
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	last := len(rest) == 1
	for _, e := range entries {
		name := path.Join(rel, e.Name())
		switch {
		case !portable.MatchName(rest[0], e.Name()):
		case e.Type()&fs.ModeSymlink != 0:
			c.leave(slot, path.Join(slot.root, name), "symlink, not followed")
		case e.IsDir() && !last:
			if err := c.walk(slot, name, rest[1:]); err != nil {
				return err
			}
		case e.Type().IsRegular() && last:
			c.read(slot, name)
		}
	}
	return nil
}

// read keeps the file at rel under slot's root unless it is over a limit,
// cannot be read or fails the export's screen.
func (c *instructionCopy) read(slot instructionSlot, rel string) {
	full := path.Join(slot.root, rel)
	f, err := c.home.OpenFile(full, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		c.leave(slot, full, "could not be read")
		return
	}
	defer func() { _ = f.Close() }()
	if info, statErr := f.Stat(); statErr != nil || !info.Mode().IsRegular() {
		c.leave(slot, full, "could not be read")
		return
	}
	content, err := io.ReadAll(io.LimitReader(f, portable.MaxAgentFileBytes+1))
	a := portable.NewAgentFile(c.agent, rel, content)
	var why string
	switch {
	case err != nil:
		why = "could not be read"
	case len(content) > portable.MaxAgentFileBytes:
		why = "over the 256 KiB limit"
	case c.bytes+len(content) > portable.MaxBytes:
		why = "over the 4 MiB limit of the copy"
	case portable.Binary(content):
		why = "binary file"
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

// carriedInstructionMounts copies the instruction files of profile's agent
// in the member home at homePath into a new snapshot under run's scratch
// directory, in place of any earlier one, and mounts what its slots mount
// read-only under the sandbox home. It returns what it left out, each as
// "~/<path> (<reason>)".
func (s *Scheduler) carriedInstructionMounts(run domain.RunID, homePath, home string, profile harness.Profile) ([]runtime.Mount, []string, error) {
	slots := instructionSlots(profile)
	if len(slots) == 0 || homePath == "" {
		return nil, nil, nil
	}
	root, err := os.OpenRoot(homePath)
	if err != nil {
		return nil, nil, fmt.Errorf("scheduler: open the member home: %w", err)
	}
	defer func() { _ = root.Close() }()
	c := &instructionCopy{home: root, agent: profile.Name, files: map[string][]byte{}, mounts: map[string]bool{}}
	for _, slot := range slots {
		if err = c.walk(slot, "", strings.Split(slot.pattern, "/")); err != nil {
			return nil, nil, fmt.Errorf("scheduler: read the member's instructions: %w", err)
		}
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
	for full, content := range c.files {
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
	return mounts, c.left, nil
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
// left instruction files out of the session's home.
func instructionsNote(left []string) string {
	return "Left out of the copy of your instructions in this carried session's home: " + strings.Join(left, "; ") + "."
}
