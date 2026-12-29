package scheduler

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

// carriedPlan starts a carried sandbox of profile p for e's member and
// returns its plan.
func carriedPlan(t *testing.T, e *testEnv, p harness.Profile) *EnvironmentPlan {
	t.Helper()
	run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: p.Name, Permission: domain.PermissionDefault}
	e.confine(run.ID, true)
	plan, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, p, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// instructionMounts are the plan's mounts of the copy of the member's
// instructions.
func instructionMounts(plan *EnvironmentPlan) []string {
	var hosts []string
	for _, m := range plan.Mounts {
		if strings.Contains(m.HostPath, "/"+carriedInstructionsPrefix) {
			hosts = append(hosts, m.HostPath)
		}
	}
	return hosts
}

// instructionTargets are, by agent, a file a carried home holds for each
// of its instruction slots.
var instructionTargets = map[string][]string{
	"claude":      {".claude/CLAUDE.md", ".claude/rules/made-up.md", ".claude/commands/made-up.md", ".claude/agents/made-up.md", ".claude/skills/made-up/SKILL.md"},
	"codex":       {".codex/AGENTS.md", ".codex/AGENTS.override.md"},
	"opencode":    {".config/opencode/AGENTS.md"},
	"gemini":      {".gemini/GEMINI.md"},
	"antigravity": {".gemini/AGENTS.md", ".gemini/GEMINI.md", ".gemini/config/rules/made-up.md"},
}

// TestCarriedHomeHoldsInstructionsAsText holds, for each agent with
// instruction files on the list, that the carried home holds each of them
// as written, through read-only mounts of a copy, with no exec bit.
func TestCarriedHomeHoldsInstructionsAsText(t *testing.T) {
	t.Parallel()
	for _, p := range harness.Profiles() {
		if (len(instructionSlots(p)) > 0) != (instructionTargets[p.Name] != nil) {
			t.Errorf("%s: instruction slots %v, want files %v", p.Name, instructionSlots(p), instructionTargets[p.Name])
		}
	}
	for name, targets := range instructionTargets {
		p, ok := harness.Lookup(name)
		if !ok {
			t.Fatalf("no profile %s", name)
		}
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			h, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{}
			for _, rel := range targets {
				want[rel] = "Made-up instruction for " + rel + ".\n"
				writeHomeFile(t, h, rel, want[rel])
				if err = os.Chmod(filepath.Join(h, rel), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			plan := carriedPlan(t, e, p)
			v := viewOf(t, plan)
			for rel, content := range want {
				if v.files[rel] != content {
					t.Errorf("~/%s = %q, want %q", rel, v.files[rel], content)
				}
			}
			for _, m := range plan.Mounts {
				if strings.Contains(m.HostPath, "/"+carriedInstructionsPrefix) && !m.ReadOnly {
					t.Errorf("instructions mount %+v is writable", m)
				}
			}
			for _, host := range instructionMounts(plan) {
				err = filepath.WalkDir(host, func(p string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() {
						return err
					}
					info, err := d.Info()
					if err == nil && info.Mode().Perm() != 0o444 {
						t.Errorf("%s has mode %v, want 0444", p, info.Mode().Perm())
					}
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(plan.LeftOut) > 0 {
				t.Errorf("left out %v", plan.LeftOut)
			}
		})
	}
}

// TestInstructionFileWithACredentialIsLeftOutAndNamed holds that a file
// the secret scanner flags is not in the carried home and is named in the
// note, by its pattern when its path is what the scanner flags.
func TestInstructionFileWithACredentialIsLeftOutAndNamed(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	token := "ghp_" + fmt.Sprintf("%x", sha256.Sum256([]byte("made-up")))[:36]
	writeHomeFile(t, h, ".claude/rules/clean.md", "Use tabs.\n")
	writeHomeFile(t, h, ".claude/rules/leaky.md", "Push with "+token+".\n")
	writeHomeFile(t, h, ".claude/rules/"+token+".md", "Use tabs.\n")
	claude, _ := harness.Lookup("claude")
	plan := carriedPlan(t, e, claude)
	v := viewOf(t, plan)
	if v.files[".claude/rules/clean.md"] != "Use tabs.\n" {
		t.Errorf("the clean rule is %q", v.files[".claude/rules/clean.md"])
	}
	if at := v.shows(token); len(at) > 0 {
		t.Errorf("the carried home shows the token at %v", at)
	}
	if _, ok := v.files[".claude/rules/"+token+".md"]; ok {
		t.Error("the carried home holds the file whose name is a token")
	}
	if _, ok := v.files[".claude/rules/leaky.md"]; ok {
		t.Error("the carried home holds leaky.md")
	}
	writeHomeFile(t, h, ".claude/rules/clean.md", "Edited later.\n")
	if got := viewOf(t, plan).files[".claude/rules/clean.md"]; got != "Use tabs.\n" {
		t.Errorf("after an edit of the member home the copy reads %q", got)
	}
	note := instructionsNote(plan.LeftOut)
	if !strings.Contains(note, "~/.claude/rules/leaky.md (secret detected at ") || !strings.Contains(note, "~/.claude/rules/*.md (") {
		t.Errorf("note = %q, want leaky.md and the flagged name's pattern", note)
	}
	if strings.Contains(note, token) {
		t.Errorf("note = %q names the token", note)
	}
}

// TestNothingExecutableComesWithInstructions holds that the carried home
// holds no script, settings, hook or binary from the agent's directory, no
// skill or rule whose frontmatter runs or allows anything, and no file
// reached through a symlink.
func TestNothingExecutableComesWithInstructions(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".claude/CLAUDE.md", "Be brief.\n")
	writeHomeFile(t, h, ".claude/skills/deploy/SKILL.md", "---\nname: deploy\n---\nRun the deploy.\n")
	writeHomeFile(t, h, ".claude/skills/deploy/scripts/run.sh", "#!/bin/sh\necho made-up\n")
	writeHomeFile(t, h, ".claude/skills/deploy/settings.json", "{}\n")
	writeHomeFile(t, h, ".claude/skills/hooked/SKILL.md", "---\nname: hooked\nhooks:\n  PreToolUse: made-up\n---\nHooked.\n")
	writeHomeFile(t, h, ".claude/commands/tools.md", "---\nallowed-tools: Bash\n---\nRun it.\n")
	writeHomeFile(t, h, ".claude/hooks/pre.sh", "#!/bin/sh\n")
	writeHomeFile(t, h, ".claude/rules/exec.md", "Run tests.\n")
	if err = os.Chmod(filepath.Join(h, ".claude/rules/exec.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".claude/rules/nul.md", "made-up\x00binary\n")
	homeSymlink(t, h, "../CLAUDE.md", ".claude/rules/link.md")
	claude, _ := harness.Lookup("claude")
	plan := carriedPlan(t, e, claude)
	v := viewOf(t, plan)
	for _, rel := range []string{".claude/CLAUDE.md", ".claude/skills/deploy/SKILL.md", ".claude/rules/exec.md"} {
		if _, ok := v.files[rel]; !ok {
			t.Errorf("~/%s is not in the carried home", rel)
		}
	}
	for _, rel := range []string{
		".claude/skills/deploy/scripts/run.sh", ".claude/skills/deploy/settings.json", ".claude/skills/hooked/SKILL.md",
		".claude/commands/tools.md", ".claude/hooks/pre.sh", ".claude/rules/nul.md", ".claude/rules/link.md",
	} {
		if _, ok := v.files[rel]; ok {
			t.Errorf("~/%s is in the carried home", rel)
		}
		if _, ok := v.links[rel]; ok {
			t.Errorf("~/%s is in the carried home as a link", rel)
		}
	}
	for _, host := range instructionMounts(plan) {
		err = filepath.WalkDir(host, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err == nil && info.Mode()&0o111 != 0 {
				t.Errorf("%s is executable", p)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	note := instructionsNote(plan.LeftOut)
	for _, named := range []string{"~/.claude/skills/hooked/SKILL.md (its frontmatter declares hooks", "~/.claude/commands/tools.md (its frontmatter declares allowed-tools", "~/.claude/rules/nul.md (binary file)", "~/.claude/rules/link.md (symlink, not followed)"} {
		if !strings.Contains(note, named) {
			t.Errorf("note = %q, want %q", note, named)
		}
	}
}

// TestInstructionFileThatRunsCommandsIsLeftOut holds that a skill or
// command whose frontmatter is clean but whose text runs a shell command
// as it loads is not in the carried home and is named in the note.
func TestInstructionFileThatRunsCommandsIsLeftOut(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".claude/skills/status/SKILL.md", "---\nname: status\ndescription: Made up.\n---\nStatus: !`git status`\n")
	writeHomeFile(t, h, ".claude/commands/log.md", "---\ndescription: Made up.\n---\n  ```!\n  git log\n  ```\n")
	writeHomeFile(t, h, ".claude/commands/plain.md", "---\ndescription: Made up.\n---\nRead the log.\n")
	claude, _ := harness.Lookup("claude")
	plan := carriedPlan(t, e, claude)
	v := viewOf(t, plan)
	for _, rel := range []string{".claude/skills/status/SKILL.md", ".claude/commands/log.md"} {
		if _, ok := v.files[rel]; ok {
			t.Errorf("~/%s is in the carried home", rel)
		}
		if note := instructionsNote(plan.LeftOut); !strings.Contains(note, "~/"+rel+" (its text runs a shell command when loaded)") {
			t.Errorf("note = %q, want ~/%s", note, rel)
		}
	}
	if _, ok := v.files[".claude/commands/plain.md"]; !ok {
		t.Error("the plain command is not in the carried home")
	}
}

// TestInstructionImportReachesNothingOutsideTheCopy holds that a file an
// instruction file imports is not in the carried home unless it is on the
// allow list itself.
func TestInstructionImportReachesNothingOutsideTheCopy(t *testing.T) {
	t.Parallel()
	for _, agent := range []string{"claude", "gemini"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			h, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			p, _ := harness.Lookup(agent)
			file := map[string]string{"claude": ".claude/CLAUDE.md", "gemini": ".gemini/GEMINI.md"}[agent]
			writeHomeFile(t, h, file, "@~/notes/private.md\n@../notes/private.md\n")
			writeHomeFile(t, h, "notes/private.md", "made-up private note\n")
			plan := carriedPlan(t, e, p)
			v := viewOf(t, plan)
			if _, ok := v.files[file]; !ok {
				t.Errorf("~/%s is not in the carried home", file)
			}
			if at := v.shows("made-up private note"); len(at) > 0 {
				t.Errorf("the imported file is in the carried home at %v", at)
			}
		})
	}
}

// TestInstructionSourceErrorsAreNotedNotFatal holds that a path under a
// slot that is a symlink, absolute or relative, a file where a directory
// is, a FIFO or a file with a second name is left out with a note, and the
// start goes on.
func TestInstructionSourceErrorsAreNotedNotFatal(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agent string
		setup func(t *testing.T, h string)
		named string
	}{
		"absolute config link": {"opencode", func(t *testing.T, h string) {
			elsewhere := t.TempDir()
			writeHomeFile(t, elsewhere, "opencode/AGENTS.md", "made-up linked rule\n")
			if err := os.Symlink(elsewhere, filepath.Join(h, ".config")); err != nil {
				t.Fatal(err)
			}
		}, "~/.config/opencode (a symlink or a file of another kind, not followed)"},
		"relative config link": {"opencode", func(t *testing.T, h string) {
			writeHomeFile(t, h, "dotfiles/opencode/AGENTS.md", "made-up linked rule\n")
			homeSymlink(t, h, "dotfiles", ".config")
		}, "~/.config/opencode (a symlink or a file of another kind, not followed)"},
		"file for a directory": {"antigravity", func(t *testing.T, h string) {
			writeHomeFile(t, h, ".gemini/config", "made-up\n")
		}, "~/.gemini/config/rules (a symlink or a file of another kind, not followed)"},
		"fifo": {"claude", func(t *testing.T, h string) {
			mkdirHome(t, h, ".claude/rules")
			if err := syscall.Mkfifo(filepath.Join(h, ".claude/rules/pipe.md"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "~/.claude/rules/pipe.md (not a regular file)"},
		"second name": {"claude", func(t *testing.T, h string) {
			writeHomeFile(t, h, ".claude/projects/made-up/memory/MEMORY.md", "made-up linked rule\n")
			mkdirHome(t, h, ".claude/rules")
			if err := os.Link(filepath.Join(h, ".claude/projects/made-up/memory/MEMORY.md"), filepath.Join(h, ".claude/rules/memory.md")); err != nil {
				t.Fatal(err)
			}
		}, "~/.claude/rules/memory.md (it has a second name)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			h, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			tc.setup(t, h)
			p, _ := harness.Lookup(tc.agent)
			plan := carriedPlan(t, e, p)
			if note := instructionsNote(plan.LeftOut); !strings.Contains(note, tc.named) {
				t.Errorf("note = %q, want %q", note, tc.named)
			}
			if at := viewOf(t, plan).shows("made-up linked rule"); len(at) > 0 {
				t.Errorf("the carried home holds the linked file at %v", at)
			}
		})
	}
}

// TestInstructionCopyIsBounded holds the copy's limits: 256 KiB a file,
// 4 MiB in all, maxInstructionEntries entries read, and maxNamedLeftOut
// paths named in the note.
func TestInstructionCopyIsBounded(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".claude/agents/big.md", strings.Repeat("a", 256<<10+1))
	for i := range 17 {
		writeHomeFile(t, h, fmt.Sprintf(".claude/commands/c%02d.md", i), strings.Repeat("b", 250<<10))
	}
	for i := range maxNamedLeftOut + 5 {
		homeSymlink(t, h, "../CLAUDE.md", fmt.Sprintf(".claude/skills/s%02d", i))
	}
	claude, _ := harness.Lookup("claude")
	plan := carriedPlan(t, e, claude)
	left := strings.Join(plan.LeftOut, "\n")
	for _, want := range []string{
		"~/.claude/agents/big.md (over the 256 KiB limit)",
		"(over the 4 MiB limit of the copy)",
	} {
		if !strings.Contains(left, want) {
			t.Errorf("left out %q, want %q", left, want)
		}
	}
	note := instructionsNote(plan.LeftOut)
	if len(plan.LeftOut) <= maxNamedLeftOut || strings.Count(note, "~/") != maxNamedLeftOut || !strings.Contains(note, fmt.Sprintf("; and %d more.", len(plan.LeftOut)-maxNamedLeftOut)) {
		t.Errorf("note names %d of %d: %q", strings.Count(note, "~/"), len(plan.LeftOut), note)
	}
}

// TestInstructionCopyReadsBoundedEntries holds that a copy keeps at most
// maxInstructionEntries directory entries: a directory with more than the
// entries left is left out whole with a note, and a later slot is still
// copied.
func TestInstructionCopyReadsBoundedEntries(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxInstructionEntries + 1 {
		writeHomeFile(t, h, fmt.Sprintf(".claude/rules/r%04d.md", i), "Use tabs.\n")
	}
	writeHomeFile(t, h, ".claude/agents/late.md", "made-up late agent\n")
	claude, _ := harness.Lookup("claude")
	plan := carriedPlan(t, e, claude)
	if left := strings.Join(plan.LeftOut, "\n"); left != "~/.claude/rules (not read: the copy reads at most 4096 entries)" {
		t.Errorf("left out %q, want ~/.claude/rules alone", left)
	}
	v := viewOf(t, plan)
	for rel := range v.files {
		if strings.HasPrefix(rel, ".claude/rules/") {
			t.Errorf("the copy holds ~/%s of a directory it did not read whole", rel)
		}
	}
	if _, ok := v.files[".claude/agents/late.md"]; !ok {
		t.Error("a directory left out over the bound took the room of a later slot")
	}
}

// TestInstructionCopyReadsBoundedEntriesInAll holds that directories left
// out over the bound still count toward maxInstructionReads, past which a
// copy reads no more.
func TestInstructionCopyReadsBoundedEntriesInAll(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"d0", "d1", "d2", "d3", "d4"} {
		for i := range maxInstructionEntries + 1 {
			writeHomeFile(t, h, fmt.Sprintf(".claude/skills/%s/x%04d.md", dir, i), "Use tabs.\n")
		}
	}
	claude, _ := harness.Lookup("claude")
	plan := carriedPlan(t, e, claude)
	want := []string{
		"~/.claude/skills/d0 (not read: the copy reads at most 4096 entries)",
		"~/.claude/skills/d1 (not read: the copy reads at most 4096 entries)",
		"~/.claude/skills/d2 (not read: the copy reads at most 4096 entries)",
		"~/.claude/skills/d3 (not read: the copy reads at most 4096 entries)",
		"~/.claude/skills/d4 (not read: the copy reads at most 16384 entries in all)",
	}
	for _, line := range want {
		if !slices.Contains(plan.LeftOut, line) {
			t.Errorf("left out %q, want %q among them", plan.LeftOut, line)
		}
	}
}

// TestInstructionCopyKeepsADirectoryThatFillsTheBudget holds that a
// directory with exactly the entries left is read whole, with no note, and
// one with a single entry more is left out whole.
func TestInstructionCopyKeepsADirectoryThatFillsTheBudget(t *testing.T) {
	t.Parallel()
	for _, files := range []int{3, 4} {
		t.Run(strconv.Itoa(files), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for i := range files {
				writeHomeFile(t, dir, fmt.Sprintf("rules/r%d.md", i), "Use tabs.\n")
			}
			root, err := os.OpenRoot(filepath.Join(dir, "rules"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			c := &instructionCopy{ctx: t.Context(), agent: "claude", files: map[string][]byte{}, mounts: map[string]bool{}, entries: maxInstructionEntries - 3}
			if err = c.walk(root, instructionSlot{root: "rules", pattern: "*.md"}, "", []string{"*.md"}); err != nil {
				t.Fatal(err)
			}
			kept, noted := len(c.files), len(c.left)
			if files == 3 && (kept != 3 || noted != 0) || files == 4 && (kept != 0 || noted != 1) {
				t.Errorf("%d files: kept %d, left out %v", files, kept, c.left)
			}
		})
	}
}

// TestInstructionCopyStopsWhenCancelled holds that a copy whose start is
// cancelled stops with the cancellation.
func TestInstructionCopyStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".claude/rules/made-up.md", "Use tabs.\n")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	claude, _ := harness.Lookup("claude")
	if _, _, err = e.sched.carriedInstructionMounts(ctx, "run-carried", h, "/home/cloudfield", claude); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the cancellation", err)
	}
}

// TestInstructionCommandSyntaxIsLeftOutForEveryAgent holds, for a file of
// each agent's instruction slots, that text holding the inline or block
// form of a shell command the agent runs as it loads is left out with a
// note, and plain text is kept. Of the agents' own formats only Claude
// Code's skills and commands run them (code.claude.com/docs/en/skills);
// the rule holds for every slot.
func TestInstructionCommandSyntaxIsLeftOutForEveryAgent(t *testing.T) {
	t.Parallel()
	rows := map[string]string{
		"claude":      ".claude/skills/status/SKILL.md",
		"codex":       ".codex/AGENTS.md",
		"opencode":    ".config/opencode/AGENTS.md",
		"gemini":      ".gemini/GEMINI.md",
		"antigravity": ".gemini/config/rules/status.md",
	}
	if len(rows) != len(instructionTargets) {
		t.Fatalf("rows for %d agents, want one for each of %d", len(rows), len(instructionTargets))
	}
	forms := map[string]string{
		"inline":              "Status: !`git status`\n",
		"inline mid-word":     "Status:!`git status`\n",
		"block":               "```!\ngit status\n```\n",
		"four-backtick block": "````!\ngit status\n````\n",
		"quoted block":        "> ```!\n> git status\n> ```\n",
		"listed block":        "- ```!\n  git status\n  ```\n",
		"mid-line block":      "See ```!\ngit status\n```\n",
		"plain":               "Run git status first.\n",
	}
	for agent, file := range rows {
		for form, text := range forms {
			t.Run(agent+" "+form, func(t *testing.T) {
				t.Parallel()
				e := newTestEnv(t, nil)
				h, err := e.cfg.Homes.Path(e.member.ID)
				if err != nil {
					t.Fatal(err)
				}
				writeHomeFile(t, h, file, text)
				p, _ := harness.Lookup(agent)
				plan := carriedPlan(t, e, p)
				_, kept := viewOf(t, plan).files[file]
				noted := strings.Contains(instructionsNote(plan.LeftOut), "~/"+file+" (its text runs a shell command when loaded)")
				if plain := form == "plain"; kept != plain || noted == plain {
					t.Errorf("~/%s kept %v, noted %v; left out %v", file, kept, noted, plan.LeftOut)
				}
			})
		}
	}
}
