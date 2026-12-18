package gitengine

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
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
// top of the work tree.
const nestedSkills = ".claude/skills"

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

// baseUnread is the note of a reset that could not read the base commit
// whole from the checkout.
const baseUnread = "The base commit could not be read whole from this checkout, so every agent settings file in the work tree was moved aside and no other change is named; compare the work tree with the base commit before the agent acts on it."

// changedNotChecked follows the list of other files changed since the
// base commit, or the notes of agent settings moved when there are none.
const changedNotChecked = "Instruction files such as AGENTS.md and CLAUDE.md and the repository's scripts are not checked; read these changes before the agent acts on them."

// setAsideAgentSettings moves aside each agent settings file, of
// agentSettingsFiles or in one of agentSettingsDirs, that is not in base
// or differs from base's, and names every other path changed since base
// that the reset did not set aside. It compares the work tree with the
// tree of base that readBaseTree read, walking it and following no
// symlink: a symlink where a settings file or one of the folders on its
// way belongs is itself the changed entry, and is moved as a link, and a
// path seen only through a symlinked folder is not walked. A settings
// file base holds unchanged stays. With no tree, when base could not be
// read whole from the checkout, every agent settings file is moved and no
// other change is named.
func (r *resetRun) setAsideAgentSettings(tree *baseTree) error {
	c, err := r.compareWorkTree(tree)
	if err != nil {
		return err
	}
	var settings []string
	for _, rel := range slices.Concat(c.changed, c.added) {
		if settingsPath(rel) {
			settings = append(settings, rel)
		}
	}
	slices.Sort(settings)
	all := slices.Concat(c.changed, c.added, c.deleted)
	moves := settingsMoves(settings, linksToChanged(c.links, all))
	if r.agent == geminiAgent && (slices.Contains(c.changed, geminiEnv) || slices.Contains(c.added, geminiEnv)) {
		moves = append(moves, moved{Kind: movedGeminiEnv, Path: geminiEnv})
	}
	for _, m := range moves {
		if err = r.setAside(m.Kind, m.Path); err != nil {
			return err
		}
	}
	lfs := slices.ContainsFunc(all, func(rel string) bool { return rel == ".lfsconfig" || strings.HasPrefix(rel, ".lfsconfig/") })
	if tree == nil {
		r.note(baseUnread)
		if lfs {
			r.note(LFSConfigChanged)
		}
		return nil
	}

	others := otherChanges(c, r.moved, tree)
	if len(others) > 0 {
		names := make([]string, 0, min(len(others), maxChangedNames))
		for _, rel := range others[:min(len(others), maxChangedNames)] {
			names = append(names, listedName(rel))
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
	if lfs {
		r.note(LFSConfigChanged)
	}
	return nil
}

// otherChanges lists, sorted, the paths of c that are not and are not in
// one of moved, each added one as tree.shownAdded names it.
func otherChanges(c treeChanges, moved []moved, tree *baseTree) []string {
	movedPaths := make(map[string]bool, len(moved))
	for _, m := range moved {
		movedPaths[m.Path] = true
	}
	var others []string
	for _, rel := range slices.Concat(c.changed, c.deleted) {
		if !underAny(movedPaths, rel) {
			others = append(others, rel)
		}
	}
	for _, rel := range c.added {
		if !underAny(movedPaths, rel) {
			others = append(others, tree.shownAdded(rel))
		}
	}
	slices.Sort(others)
	return slices.Compact(others)
}

// underAny reports whether rel or a folder on its way is one of paths.
func underAny(paths map[string]bool, rel string) bool {
	for {
		if paths[rel] {
			return true
		}
		i := strings.LastIndexByte(rel, '/')
		if i < 0 {
			return false
		}
		rel = rel[:i]
	}
}

// listedName is rel as the list of other changes names it: as noteName
// gives it, in single quotes where noteName does not quote it, so no name
// reads as a sentence of the note.
func listedName(rel string) string {
	if utf8.ValidString(rel) && strings.IndexFunc(rel, unseen) < 0 {
		return shellQuote(noteName(rel))
	}
	return noteName(rel)
}

// linksToChanged lists, sorted, each symlink of links, those base holds
// unchanged at a settings path with their targets, whose target, taken as
// a path in the work tree, is one of changed, the paths changed, added or
// deleted since base, holds one or is in one. An absolute target is not
// one.
func linksToChanged(links map[string]string, changed []string) []string {
	sorted := slices.Sorted(slices.Values(changed))
	set := make(map[string]bool, len(changed))
	for _, c := range changed {
		set[c] = true
	}
	var out []string
	for rel, target := range links {
		if path.IsAbs(target) {
			continue
		}
		to := path.Join(path.Dir(rel), target)
		i, _ := slices.BinarySearch(sorted, to+"/")
		if to == "." || underAny(set, to) || i < len(sorted) && strings.HasPrefix(sorted[i], to+"/") {
			out = append(out, rel)
		}
	}
	slices.Sort(out)
	return out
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
	folders := map[string]bool{}
	for d, n := range in {
		if n > maxSettingsInDir {
			moves = append(moves, moved{Kind: movedSettingsFolder, Path: d})
			folders[d] = true
		}
	}
	for _, rel := range settings {
		if !underAny(folders, rel) {
			moves = append(moves, moved{Kind: movedSettings, Path: rel})
		}
	}
	for _, rel := range links {
		if !underAny(folders, rel) {
			moves = append(moves, moved{Kind: movedSettingsLink, Path: rel})
		}
	}
	slices.SortFunc(moves, func(a, b moved) int { return strings.Compare(a.Path, b.Path) })
	return moves
}

// settingsSentence is the note for m, agent settings set aside, from a
// fixed template; a path that cannot go in a command line whole is shown
// as noteName gives it, with no command.
func (m moved) settingsSentence() string {
	to := shellQuote(m.To)
	if m.Kind == movedGeminiEnv {
		return "'.env', new or changed since the base commit, was moved to " + to + " because Gemini loads it as the session's environment; " + m.command() + " puts it back."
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
	return what + path + how + to + "; " + m.command() + " puts it back."
}
