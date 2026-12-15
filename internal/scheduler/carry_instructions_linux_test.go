package scheduler

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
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

func exampleOf(pattern string) string {
	return strings.NewReplacer("*.md", "made-up.md", "*", "made-up").Replace(pattern)
}

// TestCarriedHomeHoldsInstructionsAsText holds, for each agent with
// instruction files on the list, that the carried home holds each of them
// as written, through read-only mounts of a copy, with no exec bit.
func TestCarriedHomeHoldsInstructionsAsText(t *testing.T) {
	t.Parallel()
	for _, p := range harness.Profiles() {
		slots := instructionSlots(p)
		if len(slots) == 0 {
			continue
		}
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			h, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{}
			for _, s := range slots {
				rel := path.Join(s.root, exampleOf(s.pattern))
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
