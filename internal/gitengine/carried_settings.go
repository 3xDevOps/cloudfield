package gitengine

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
)

// agentSettingsFiles are the files of a work tree that a supported agent
// reads as the project's settings and that can run a command, load a
// tool, server or code, or change what the agent may do without asking;
// agentSettingsDirs are the folders whose files it reads so. Each path is
// one the agent's own documentation or source names, or for Cursor its
// harness profile's project settings, MCP servers and hooks.
var (
	agentSettingsFiles = []string{
		// Claude Code; Copilot reads the two settings files and .mcp.json.
		".claude/settings.json", ".claude/settings.local.json", ".mcp.json",
		// Codex.
		".codex/config.toml", ".codex/hooks.json",
		// Gemini.
		".gemini/settings.json", ".gemini/.env", ".gemini/sandbox.Dockerfile", ".gemini/sandbox-macos-custom.sb",
		// opencode.
		"opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc", ".opencode/package.json",
		// Cursor.
		".cursor/cli.json", ".cursor/hooks.json", ".cursor/mcp.json",
		// Copilot.
		".github/copilot/settings.json", ".github/copilot/settings.local.json", ".github/mcp.json",
		// omp, beside the files of other agents it reads.
		"mcp.json", ".claude/mcp.json", ".claude/.mcp.json",
		// Antigravity.
		".agents/hooks.json", ".agents/mcp_config.json",
	}
	agentSettingsDirs = []string{
		".claude/agents", ".claude/commands", ".claude/skills", ".claude/workflows",
		".codex/agents", ".codex/rules",
		".agents/plugins", ".agents/skills",
		".gemini/agents", ".gemini/commands", ".gemini/skills",
		".opencode/agent", ".opencode/agents", ".opencode/command", ".opencode/commands", ".opencode/mode", ".opencode/modes",
		".opencode/plugin", ".opencode/plugins", ".opencode/skills", ".opencode/tools",
		".github/agents", ".github/hooks", ".github/skills",
		".omp", ".pi",
	}
)

// nestedSkills is the folder Claude Code also reads skills from below the
// top of the work tree, and nestedSkillsSpecs the pathspecs git lists
// added entries of it under at any depth.
const nestedSkills = ".claude/skills"

var nestedSkillsSpecs = []string{":(glob)**/" + nestedSkills + "/**", ":(glob)**/" + nestedSkills, ":(glob)**/.claude"}

// geminiAgent is Gemini's harness, and geminiEnv the file it loads as the
// session's environment from the top of the work tree, which a reset sets
// aside for a Gemini session.
const (
	geminiAgent = "gemini"
	geminiEnv   = ".env"
)

const (
	// maxSettingsInDir is the most files a reset moves one by one out of
	// one settings folder; a folder with more is moved whole.
	maxSettingsInDir = 32
	// maxChangedNames bounds the other changed files a reset names.
	maxChangedNames = 50
)

// settingsKept follows the notes of a reset that moved agent settings.
const settingsKept = "The agent settings set aside can run commands or change what the agent may do; read them before you put them back."

// changedNotChecked follows the list of other files changed since the
// base commit, or the notes of agent settings moved when there are none.
const changedNotChecked = "Instruction files such as AGENTS.md and CLAUDE.md and the repository's scripts are not checked; read these changes before the agent acts on them."

// setAsideAgentSettings moves aside each agent settings file, of
// agentSettingsFiles or in one of agentSettingsDirs, that is not in base
// or differs from base's, and names every other path changed since base
// that the reset did not set aside.
// It reads the work tree only through git, which follows no symlink: a
// symlink where a settings file or one of the folders on its way belongs
// is itself the changed entry, and is moved as a link. A settings file
// base holds unchanged stays.
func (r *resetRun) setAsideAgentSettings(base string, git ResetGit) error {
	if base == "" {
		return errors.New("compare the work tree with its base commit: no base commit")
	}
	tracked, err := changedSince(base, git)
	if err != nil {
		return err
	}
	added, err := r.listSettings(git, "--others")
	if err != nil {
		return fmt.Errorf("list the agent settings the work tree adds: %w", err)
	}
	var settings []string
	env := false
	for _, rel := range slices.Concat(tracked, added) {
		env = env || r.agent == geminiAgent && rel == geminiEnv
		if settingsPath(rel) && !slices.Contains(settings, rel) && r.present(rel) {
			settings = append(settings, rel)
		}
	}
	slices.Sort(settings)
	links, err := r.linksToChanged(tracked, git)
	if err != nil {
		return err
	}
	moves := settingsMoves(settings, links)
	if env && r.present(geminiEnv) {
		moves = append(moves, moved{Kind: movedGeminiEnv, Path: geminiEnv})
	}
	for _, m := range moves {
		if err = r.setAside(m.Kind, m.Path); err != nil {
			return err
		}
	}

	if tracked, err = changedSince(base, git); err != nil {
		return err
	}
	untracked, err := git(true, nil, "ls-files", "--others", "--directory", "--no-empty-directory", "-z")
	if err != nil {
		return fmt.Errorf("list the files the work tree adds: %w", err)
	}
	var others []string
	for _, rel := range append(tracked, splitNull(untracked)...) {
		if !slices.ContainsFunc(r.moved, func(m moved) bool { return rel == m.Path || strings.HasPrefix(rel, m.Path+"/") }) {
			others = append(others, rel)
		}
	}
	slices.Sort(others)
	others = slices.Compact(others)
	if len(others) > 0 {
		names := make([]string, 0, min(len(others), maxChangedNames))
		for _, rel := range others[:min(len(others), maxChangedNames)] {
			names = append(names, noteName(rel))
		}
		list := strings.Join(names, ", ")
		if more := len(others) - len(names); more > 0 {
			list += " and " + strconv.Itoa(more) + " more"
		}
		r.note("Changed or deleted since the base commit and not moved: " + list + ".")
	}
	if len(others) > 0 || slices.ContainsFunc(r.moved, moved.settings) {
		r.note(changedNotChecked)
	}
	return nil
}

// listSettings runs git ls-files with args, NUL-ended, over the settings
// paths of settingsPathspecs, the top .env for a Gemini session, and
// nestedSkills folders at any depth.
func (r *resetRun) listSettings(git ResetGit, args ...string) ([]string, error) {
	specs := settingsPathspecs()
	if r.agent == geminiAgent {
		specs = append(specs, geminiEnv)
	}
	top, err := git(true, nil, slices.Concat([]string{"--literal-pathspecs", "ls-files"}, args, []string{"-z", "--"}, specs)...)
	if err != nil {
		return nil, err
	}
	nested, err := git(true, nil, slices.Concat([]string{"ls-files"}, args, []string{"-z", "--"}, nestedSkillsSpecs)...)
	if err != nil {
		return nil, err
	}
	return slices.Concat(splitNull(top), splitNull(nested)), nil
}

// linksToChanged lists each symlink at a settings path that the index
// holds, given the tracked paths changed since base, whose target, read
// without following it and taken as a path in the work tree, is new or
// changed since base, holds such a path or is in one. An absolute target
// is not one.
func (r *resetRun) linksToChanged(tracked []string, git ResetGit) ([]string, error) {
	staged, err := r.listSettings(git, "--stage")
	if err != nil {
		return nil, fmt.Errorf("list the agent settings the index holds: %w", err)
	}
	var changed, links []string
	listed := false
	for _, line := range staged {
		meta, rel, ok := strings.Cut(line, "\t")
		if !ok || !strings.HasPrefix(meta, "120000 ") || !settingsPath(rel) {
			continue
		}
		if !r.present(rel) {
			continue
		}
		target, linkErr := r.root.Readlink(rel)
		if linkErr != nil || path.IsAbs(target) {
			continue
		}
		to := path.Join(path.Dir(rel), target)
		if !listed {
			untracked, listErr := git(true, nil, "ls-files", "--others", "--directory", "-z")
			if listErr != nil {
				return nil, fmt.Errorf("list the files the work tree adds: %w", listErr)
			}
			changed, listed = slices.Concat(tracked, splitNull(untracked)), true
		}
		if slices.ContainsFunc(changed, func(c string) bool {
			return to == "." || c == to || strings.HasPrefix(c, to+"/") || strings.HasPrefix(to, c+"/")
		}) {
			links = append(links, rel)
		}
	}
	return links, nil
}

// changedSince lists the tracked paths of the work tree that differ from
// base, deleted ones included.
func changedSince(base string, git ResetGit) ([]string, error) {
	out, err := git(true, nil, "diff", "--name-only", "--no-renames", "-z", base, "--")
	if err != nil {
		return nil, fmt.Errorf("compare the work tree with its base commit: %w", err)
	}
	return splitNull(out), nil
}

// present reports whether rel is in the work tree, each folder on its way
// a folder and not a symlink: git lists a deleted file as changed too,
// and a path seen only through a symlinked folder is not there.
func (r *resetRun) present(rel string) bool {
	at, err := underPath(r.root, rel)
	return err == nil && at == rel
}

// settingsPathspecs are the paths git lists added settings under: each
// of agentSettingsFiles and agentSettingsDirs and each folder on their
// way, which git lists as one entry when it is not a folder.
func settingsPathspecs() []string {
	var specs []string
	for _, p := range append(slices.Clone(agentSettingsFiles), agentSettingsDirs...) {
		for i := range p {
			if p[i] == '/' {
				specs = append(specs, p[:i])
			}
		}
		specs = append(specs, p)
	}
	slices.Sort(specs)
	return slices.Compact(specs)
}

// settingsPath reports whether rel, a path git lists as a file, is an
// agent settings file, a file in a settings folder, or an entry that is
// not a folder where such a folder or one on its way belongs.
func settingsPath(rel string) bool {
	if slices.Contains(agentSettingsFiles, rel) || slices.Contains(agentSettingsDirs, rel) || settingsDir(rel) != "" {
		return true
	}
	if base := "/" + rel; strings.HasSuffix(base, "/"+nestedSkills) || strings.HasSuffix(base, "/.claude") {
		return true
	}
	for _, p := range append(slices.Clone(agentSettingsFiles), agentSettingsDirs...) {
		if strings.HasPrefix(p, rel+"/") {
			return true
		}
	}
	return false
}

// settingsDir is the settings folder rel is in: one of agentSettingsDirs
// or a nestedSkills folder at any depth, or "" for none.
func settingsDir(rel string) string {
	for _, d := range agentSettingsDirs {
		if strings.HasPrefix(rel, d+"/") {
			return d
		}
	}
	if i := strings.Index("/"+rel, "/"+nestedSkills+"/"); i >= 0 {
		return rel[:i+len(nestedSkills)]
	}
	return ""
}

// settingsMoves are the entries to move for settings and for links, the
// symlinks of linksToChanged, sorted, with their kind: a settings folder
// holding more than maxSettingsInDir settings is moved whole, and an entry
// under one moved before it, such as a symlink where a folder belongs, is
// not moved again.
func settingsMoves(settings, links []string) []moved {
	in := map[string]int{}
	for _, rel := range settings {
		if d := settingsDir(rel); d != "" {
			in[d]++
		}
	}
	var moves []moved
	for d, n := range in {
		if n > maxSettingsInDir {
			moves = append(moves, moved{Kind: movedSettingsFolder, Path: d})
		}
	}
	for _, rel := range settings {
		if !slices.ContainsFunc(moves, func(m moved) bool { return strings.HasPrefix(rel, m.Path+"/") }) {
			moves = append(moves, moved{Kind: movedSettings, Path: rel})
		}
	}
	for _, rel := range links {
		if !slices.ContainsFunc(moves, func(m moved) bool { return rel == m.Path || strings.HasPrefix(rel, m.Path+"/") }) {
			moves = append(moves, moved{Kind: movedSettingsLink, Path: rel})
		}
	}
	slices.SortFunc(moves, func(a, b moved) int { return strings.Compare(a.Path, b.Path) })
	return moves
}

// splitNull splits git's NUL-ended list.
func splitNull(out string) []string {
	var names []string
	for name := range strings.SplitSeq(out, "\x00") {
		if name != "" {
			names = append(names, strings.TrimSuffix(name, "/"))
		}
	}
	return names
}

// settingsSentence is the note for m, agent settings set aside, from a
// fixed template; a path that cannot go in a command line whole is shown
// as noteName gives it, with no command.
func (m moved) settingsSentence() string {
	to := shellQuote(m.To)
	if m.Kind == movedGeminiEnv {
		return "'.env', new or changed since the base commit, was moved to " + to + " because Gemini loads it as the session's environment; mv " + to + " '.env' puts it back."
	}
	what, how := "Agent settings file ", ", new or changed since the base commit, was moved to "
	switch m.Kind {
	case movedSettingsFolder:
		what, how = "Agent settings folder ", " held more than "+strconv.Itoa(maxSettingsInDir)+" files new or changed since the base commit and was moved whole to "
	case movedSettingsLink:
		what, how = "Agent settings link ", ", unchanged, points to a path new or changed since the base commit and was moved to "
	}
	if !commandPath(m.Path) {
		return what + noteName(m.Path) + how + to + "; its name cannot go in a command line here, so move it back by hand."
	}
	path := shellQuote(m.Path)
	return what + path + how + to + "; mv " + to + " " + path + " puts it back."
}
