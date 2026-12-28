package gitengine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// resetGitPaths are the paths under a checkout's .git, beside its config
// and hooks, that make git run, follow or resume something; ResetCarriedGit
// removes them, with every BISECT_ file, and sets .git/modules aside. A new checkout has none of them:
// it is a clone of a workspace repository, which is never shallow.
var resetGitPaths = []string{
	"AUTO_MERGE", "CHERRY_PICK_HEAD", "MERGE_HEAD", "MERGE_MODE", "MERGE_MSG", "MERGE_RR", "REVERT_HEAD",
	"branches", "commondir", "config.worktree", "info/attributes", "info/grafts",
	"objects/info/alternates", "objects/info/http-alternates", "rebase-apply", "rebase-merge",
	"remotes", "rr-cache", "sequencer", "shallow", "worktrees",
}

const (
	// resetPlanFile is where a reset records what it removes before it
	// removes anything.
	resetPlanFile = "cloudfield-reset-plan"
	// restoreLinesFile, in a set-aside folder, holds the command that
	// puts back each entry a reset set aside.
	restoreLinesFile = "restore-lines.txt"
	// setAsidePrefix starts the name of the folder under .git a reset moves
	// git directories to; 16 random hex digits end it, so it is always a
	// new one and no path made before the reset can name it.
	setAsidePrefix = "cloudfield-set-aside-"
	// maxPlanBytes and maxPlanNames bound what a reset reads of a plan
	// it finds.
	maxPlanBytes = 1 << 20
	maxPlanNames = 200
	// maxNoteName bounds each key or path a reset names.
	maxNoteName = 120
	// maxCommandPath bounds a path a note puts in a command.
	maxCommandPath = 1024
)

// maxResetEntries bounds the entries a reset reads from one listing and,
// in all, from the work tree.
var maxResetEntries = 1 << 20

// maxRestoreLines bounds the entries set aside a reset's notes name one
// by one.
var maxRestoreLines = 100

// errTooManyEntries is listDir's error for a directory over
// maxResetEntries entries.
var errTooManyEntries = errors.New("too many entries")

// workTreeTooLarge is the reset's error for a work tree it cannot walk
// whole.
func workTreeTooLarge() error {
	return fmt.Errorf("the work tree holds more than %d files and directories, the most a reset after a carried sandbox reads; the session stays stopped. Start a new session from its branch; work that was not pushed stays in this session's checkout", maxResetEntries)
}

// planUnread is the note for a plan a reset finds and cannot read.
const planUnread = "An earlier record in .git/" + resetPlanFile + " could not be read and was dropped."

// setAsideKept follows the notes of a reset that set anything aside.
const setAsideKept = "What was set aside keeps the git settings and hooks the carried session wrote; read them before you use it."

// The kinds of a moved entry.
const (
	movedRepo           = "repo"
	movedSubmodule      = "submodule"
	movedModules        = "modules"
	movedSettings       = "settings"
	movedSettingsFolder = "settings-folder"
	movedSettingsLink   = "settings-link"
	movedGeminiEnv      = "gemini-env"
)

// setAsideTo matches where a reset moves an entry to.
var setAsideTo = regexp.MustCompile(`^\.git/` + setAsidePrefix + `[0-9a-f]{16}/[1-9][0-9]{0,6}$`)

// moved is one entry a reset set aside: its kind, the path it had and
// where it went, relative to the work tree.
type moved struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	To   string `json:"to"`
}

// sentence is the note for m, from a fixed template; a path that cannot go
// in a command line whole is shown as noteName gives it, with no command.
func (m moved) sentence() string {
	if m.settings() {
		return m.settingsSentence()
	}
	to := shellQuote(m.To)
	if m.Kind == movedModules {
		return "The commits of this checkout's submodules in .git/modules were moved to " + to + "; " + m.command() + " puts them back."
	}
	prefix, tail := "", ""
	if m.Kind == movedSubmodule {
		prefix, tail = "Submodule ", " with any uncommitted work in it"
	}
	if !commandPath(m.Path) {
		return prefix + noteName(m.Path) + " was moved to " + to + tail + "; its name cannot go in a command line here, so move it back by hand."
	}
	path := shellQuote(m.Path)
	if m.Kind == movedSubmodule {
		return prefix + path + " was moved to " + to + tail + "; " + m.command() + " checks it out again."
	}
	return path + " was moved to " + to + "; " + m.command() + " puts it back."
}

// command is the command that puts m back, run at the top of the work
// tree, or "" when m's path cannot go in a command line.
func (m moved) command() string {
	to := shellQuote(m.To)
	switch {
	case m.Kind == movedModules:
		return "mv -- " + to + " .git/modules"
	case m.Kind == movedGeminiEnv:
		return "mv -- " + to + " '.env'"
	case !commandPath(m.Path):
		return ""
	case m.Kind == movedSubmodule:
		return "git submodule update --init -- " + restoreArg(m.Path)
	}
	return "mv -- " + to + " " + restoreArg(m.Path)
}

// settings reports whether m is agent settings a reset set aside.
func (m moved) settings() bool {
	return m.Kind == movedSettings || m.Kind == movedSettingsFolder || m.Kind == movedSettingsLink || m.Kind == movedGeminiEnv
}

// commandPath reports whether s can go in a command line a person
// copies: UTF-8 of at most maxCommandPath bytes with no control or
// format character.
func commandPath(s string) bool {
	return s != "" && len(s) <= maxCommandPath && utf8.ValidString(s) && strings.IndexFunc(s, unseen) < 0
}

// unseen reports whether r is a control or format character, which a
// terminal or page does not show as itself.
func unseen(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

// shellQuote is s in single quotes for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// restoreArg is the path p of the work tree quoted for a command that puts
// something back, starting with ./ when p starts with -, so no command
// reads it as an option.
func restoreArg(p string) string {
	if strings.HasPrefix(p, "-") {
		p = "./" + p
	}
	return shellQuote(p)
}

// fileOwner is the user and group that own a file.
type fileOwner struct{ uid, gid int }

// resetRun is one ResetCarriedGit: the checkout's roots, the owner of its
// .git, and what it removed, set aside and notes so far.
type resetRun struct {
	root, git *os.Root
	owner     *fileOwner
	// token is the one a plan must carry to count, and agent the harness
	// of the session's agent.
	token   string
	agent   string
	removed []string
	moved   []moved
	notes   []string
	// aside is the folder under .git this run sets aside to, once made,
	// and count how many entries it holds.
	aside string
	count int
}

// remove names each of names as removed, once.
func (r *resetRun) remove(names ...string) {
	for _, name := range names {
		if name = noteName(name); !slices.Contains(r.removed, name) {
			r.removed = append(r.removed, name)
		}
	}
}

// note adds the sentence s, once.
func (r *resetRun) note(s string) {
	if !slices.Contains(r.notes, s) {
		r.notes = append(r.notes, s)
	}
}

// noteName is s as a reset names it: quoted when it holds a control or
// format character or is not UTF-8, and cut to maxNoteName bytes.
func noteName(s string) string {
	if !utf8.ValidString(s) || strings.IndexFunc(s, unseen) >= 0 {
		s = strconv.Quote(s)
	}
	if len(s) <= maxNoteName {
		return s
	}
	cut := maxNoteName - len("...")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

type resetPlan struct {
	Token   string   `json:"token"`
	Removed []string `json:"removed"`
	Moved   []moved  `json:"moved"`
}

// readPlan adds the names of a plan an earlier attempt of this reset left,
// one that carries its token, at most maxPlanNames of each kind: removed
// names as noteName gives them, and each moved entry whose kind is known,
// whose path is one a reset moves from and whose folder is one a reset
// makes and is there; a plan it cannot read or that carries another token
// adds planUnread. A plan never
// decides what is removed, and its entries become notes only through the
// fixed templates of moved.sentence.
func (r *resetRun) readPlan() {
	f, err := rootfs.Open(r.git, resetPlanFile)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var plan resetPlan
	if err == nil {
		var data []byte
		data, err = io.ReadAll(io.LimitReader(f, maxPlanBytes+1))
		_ = f.Close()
		if err == nil && len(data) > maxPlanBytes {
			err = errors.New("too large")
		}
		if err == nil {
			err = json.Unmarshal(data, &plan)
		}
	}
	if err == nil && (r.token == "" || plan.Token != r.token) {
		err = errors.New("not this reset's")
	}
	if err != nil {
		r.note(planUnread)
		return
	}
	r.remove(plan.Removed[:min(len(plan.Removed), maxPlanNames)]...)
	for _, m := range plan.Moved[:min(len(plan.Moved), maxPlanNames)] {
		switch {
		case m.Kind != movedRepo && m.Kind != movedSubmodule && m.Kind != movedModules && m.Kind != movedSettings && m.Kind != movedSettingsFolder && m.Kind != movedSettingsLink && m.Kind != movedGeminiEnv,
			m.Kind == movedGeminiEnv && m.Path != geminiEnv,
			m.Kind == movedModules && m.Path != ".git/modules",
			m.Kind != movedModules && (!canonicalPath(m.Path) || m.Path == ".git" || strings.HasPrefix(m.Path, ".git/")),
			!setAsideTo.MatchString(m.To),
			slices.ContainsFunc(r.moved, func(o moved) bool { return o.To == m.To }):
			continue
		}
		if _, err = r.git.Lstat(strings.TrimPrefix(m.To, ".git/")); err == nil {
			r.moved = append(r.moved, m)
		}
	}
}

// reset is what the run removed and its notes: a sentence for each entry
// set aside, at most maxRestoreLines and then where the commands for all
// of them are, then setAsideKept and settingsKept for what they follow,
// then its other notes.
func (r *resetRun) reset() guest.Reset {
	var notes []string
	git, settings := false, false
	for i, m := range r.moved {
		if i < maxRestoreLines {
			notes = append(notes, m.sentence())
		}
		git, settings = git || !m.settings(), settings || m.settings()
	}
	if more := len(r.moved) - maxRestoreLines; more > 0 {
		notes = append(notes, strconv.Itoa(more)+" more entries were moved aside; the command that puts each back is in "+shellQuote(r.restoreFile())+".")
	}
	if git {
		notes = append(notes, setAsideKept)
	}
	if settings {
		notes = append(notes, settingsKept)
	}
	return guest.Reset{Removed: r.removed, Notes: append(notes, r.notes...)}
}

// restoreFile is where writeRestoreLines writes: in the folder this run
// set aside into, or that of the last entry an earlier attempt did.
func (r *resetRun) restoreFile() string {
	folder := ".git/" + r.aside
	if r.aside == "" {
		folder = path.Dir(r.moved[len(r.moved)-1].To)
	}
	return folder + "/" + restoreLinesFile
}

// writeRestoreLines writes, when anything was set aside, the command that
// puts back each entry to restoreFile, readable by its owner alone: a
// line of sh for each, or a comment for one no command line can name.
func (r *resetRun) writeRestoreLines() error {
	if len(r.moved) == 0 {
		return nil
	}
	lines := []string{"# The commands that put back what the reset after a carried sandbox set aside; run them at the top of the work tree."}
	for _, m := range r.moved {
		if command := m.command(); command != "" {
			lines = append(lines, command)
		} else {
			lines = append(lines, "# "+noteName(m.Path)+" cannot go in a command line; move it back by hand from "+shellQuote(m.To)+".")
		}
	}
	rel := strings.TrimPrefix(r.restoreFile(), ".git/")
	if err := r.git.RemoveAll(rel); err != nil {
		return fmt.Errorf("write the restore lines: %w", err)
	}
	f, err := r.git.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL|openNoFollow, 0o600)
	if err != nil {
		return fmt.Errorf("write the restore lines: %w", err)
	}
	_, err = f.WriteString(strings.Join(lines, "\n") + "\n")
	if err == nil && r.owner != nil {
		err = f.Chown(r.owner.uid, r.owner.gid)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write the restore lines: %w", err)
	}
	return nil
}

// writePlan records what the run removed and notes so far.
func (r *resetRun) writePlan() error {
	data, err := json.Marshal(resetPlan{Token: r.token, Removed: r.removed, Moved: r.moved})
	if err != nil {
		return err
	}
	if info, statErr := r.git.Lstat(resetPlanFile); statErr == nil && !info.Mode().IsRegular() {
		if err = r.git.RemoveAll(resetPlanFile); err != nil {
			return fmt.Errorf("record the reset: %w", err)
		}
	}
	if err = replaceGitFile(r.git, resetPlanFile, data, r.owner); err != nil {
		return fmt.Errorf("record the reset: %w", err)
	}
	return nil
}

// gitStatePaths lists, under gitRoot, each hook other than git's samples,
// or "hooks" when that is not a directory, then each of resetGitPaths and
// BISECT_ files there, as removeUnder would remove it.
func gitStatePaths(gitRoot *os.Root) ([]string, error) {
	var out []string
	info, err := gitRoot.Lstat("hooks")
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	case !info.IsDir():
		out = append(out, "hooks")
	default:
		var hooks []fs.DirEntry
		if hooks, err = listDir(gitRoot, "hooks"); err != nil {
			return nil, err
		}
		for _, e := range hooks {
			if !strings.HasSuffix(e.Name(), ".sample") || !e.Type().IsRegular() {
				out = append(out, "hooks/"+e.Name())
			}
		}
	}
	top, err := listDir(gitRoot, ".")
	if err != nil {
		return nil, err
	}
	paths := slices.Clone(resetGitPaths)
	for _, e := range top {
		if strings.HasPrefix(e.Name(), "BISECT_") {
			paths = append(paths, e.Name())
		}
	}
	for _, rel := range paths {
		at, err := underPath(gitRoot, rel)
		if err != nil {
			return nil, err
		}
		if at != "" && !slices.Contains(out, at) {
			out = append(out, at)
		}
	}
	return out, nil
}

// listDir lists the directory rel of root, opened without following a
// symlink, sorted, at most maxResetEntries entries.
func listDir(root *os.Root, rel string) ([]fs.DirEntry, error) {
	dir := root
	if rel != "." {
		var err error
		if dir, err = rootfs.OpenRoot(root, rel); err != nil {
			return nil, err
		}
		defer func() { _ = dir.Close() }()
	}
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	entries, err := f.ReadDir(maxResetEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > maxResetEntries {
		return nil, fmt.Errorf("%s holds more than %d entries: %w", rel, maxResetEntries, errTooManyEntries)
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}

// underPath is what removeUnder would remove for rel: rel, or the first
// directory on the way that is a symlink or another file; "" when there is
// nothing there.
func underPath(gitRoot *os.Root, rel string) (string, error) {
	parts := strings.Split(rel, "/")
	for i := range parts {
		at := path.Join(parts[:i+1]...)
		info, err := gitRoot.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if i == len(parts)-1 || !info.IsDir() {
			return at, nil
		}
	}
	return "", nil
}

// removeUnder removes what underPath names for rel, following nothing.
func removeUnder(gitRoot *os.Root, rel string) error {
	at, err := underPath(gitRoot, rel)
	if err != nil || at == "" {
		return err
	}
	return gitRoot.RemoveAll(at)
}

// removeGitPath removes rel, one of gitStatePaths, and puts an empty
// hooks directory in place of a hooks path that was not one.
func removeGitPath(gitRoot *os.Root, rel string, owner *fileOwner) error {
	if hook, ok := strings.CutPrefix(rel, "hooks/"); ok {
		hooks, err := rootfs.OpenRoot(gitRoot, "hooks")
		if err != nil {
			return err
		}
		defer func() { _ = hooks.Close() }()
		return hooks.RemoveAll(hook)
	}
	if err := removeUnder(gitRoot, rel); err != nil {
		return err
	}
	if rel == "hooks" {
		return mkdirOwned(gitRoot, "hooks", owner)
	}
	return nil
}

// nestedGit is a git directory in a work tree: a .git, a directory when
// dir is true, or a bare repository, which dir also marks.
type nestedGit struct {
	path string
	dir  bool
}

// nestedGitDirs walks the work tree of root, following no symlink, for
// every .git other than its own and every directory bareRepo takes for a
// repository. It does not walk into either. It reads
// at most maxResetEntries entries in all.
func nestedGitDirs(root *os.Root) ([]nestedGit, error) {
	var out []nestedGit
	queue, seen := []string{"."}, 0
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		entries, err := listDir(root, dir)
		if seen += len(entries); errors.Is(err, errTooManyEntries) || seen > maxResetEntries {
			return nil, workTreeTooLarge()
		}
		if err != nil {
			return nil, fmt.Errorf("look for git directories in the work tree: %w", err)
		}
		for _, e := range entries {
			rel := path.Join(dir, e.Name())
			switch {
			case e.Name() == ".git" && dir == ".":
			case e.Name() == ".git":
				out = append(out, nestedGit{path: rel, dir: e.IsDir()})
			case !e.IsDir():
			case bareRepo(root, rel):
				out = append(out, nestedGit{path: rel, dir: true})
			default:
				queue = append(queue, rel)
			}
		}
	}
	return out, nil
}

// bareRepo reports whether the directory rel of root is one git takes for
// a repository: it holds a HEAD that is not a directory, and objects and
// refs, or a commondir naming where they are. Any kind of entry counts,
// since git follows a symlink there.
func bareRepo(root *os.Root, rel string) bool {
	dir, err := rootfs.OpenRoot(root, rel)
	if err != nil {
		return false
	}
	defer func() { _ = dir.Close() }()
	if head, headErr := dir.Lstat("HEAD"); headErr != nil || head.IsDir() {
		return false
	}
	if _, err = dir.Lstat("commondir"); err == nil {
		return true
	}
	for _, sub := range []string{"objects", "refs"} {
		if _, err = dir.Lstat(sub); err != nil {
			return false
		}
	}
	return true
}

// dropNested removes n when it is a file and sets it aside when it is a
// directory.
func (r *resetRun) dropNested(n nestedGit) error {
	if !n.dir {
		if err := r.root.Remove(n.path); err != nil {
			return fmt.Errorf("remove %s: %w", n.path, err)
		}
		return nil
	}
	return r.setAside(movedRepo, n.path)
}

// setAside moves rel, a path of the work tree, to the next numbered entry
// of this run's folder under .git, made on first use under a random name,
// and records it as kind in the plan before the move.
func (r *resetRun) setAside(kind, rel string) error {
	if r.aside == "" {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return fmt.Errorf("set aside %s: %w", rel, err)
		}
		name := setAsidePrefix + hex.EncodeToString(random[:])
		if err := r.git.Mkdir(name, 0o700); err != nil {
			return fmt.Errorf("set aside %s: %w", rel, err)
		}
		if r.owner != nil {
			if err := r.git.Lchown(name, r.owner.uid, r.owner.gid); err != nil {
				return fmt.Errorf("set aside %s: %w", rel, err)
			}
		}
		r.aside = name
	}
	r.count++
	m := moved{Kind: kind, Path: rel, To: ".git/" + r.aside + "/" + strconv.Itoa(r.count)}
	r.moved = append(r.moved, m)
	if err := r.writePlan(); err != nil {
		return err
	}
	if err := r.root.Rename(rel, m.To); err != nil {
		return fmt.Errorf("set aside %s: %w", rel, err)
	}
	return nil
}

// setAsideGitlinks sets aside the folder of each gitlink of tree, or of
// the index when there is no tree, that is a directory with entries, so
// the submodule can be checked out again once its git directory under
// .git/modules is gone.
func (r *resetRun) setAsideGitlinks(tree *baseTree, git ResetGit) error {
	var gitlinks []string
	if tree != nil {
		for rel, f := range tree.files {
			if f.mode == "160000" {
				gitlinks = append(gitlinks, rel)
			}
		}
		slices.Sort(gitlinks)
	} else {
		out, err := git(true, nil, "ls-files", "--stage", "-z")
		if err != nil {
			return fmt.Errorf("list the gitlinks of the index: %w", err)
		}
		for entry := range strings.SplitSeq(out, "\x00") {
			if meta, rel, ok := strings.Cut(entry, "\t"); ok && strings.HasPrefix(meta, "160000 ") {
				gitlinks = append(gitlinks, rel)
			}
		}
	}
	for _, rel := range gitlinks {
		if !r.populated(rel) {
			continue
		}
		if err := r.setAside(movedSubmodule, rel); err != nil {
			return err
		}
	}
	return nil
}

// populated reports whether rel of the work tree is a directory, reached
// through no symlink, that holds an entry.
func (r *resetRun) populated(rel string) bool {
	if !canonicalPath(rel) {
		return false
	}
	entries, err := listDir(r.root, rel)
	return err == nil && len(entries) > 0
}

// dropIndexMarks clears the assume-unchanged and skip-worktree marks of
// the index, which hide a path's changes from git status and git diff.
func (r *resetRun) dropIndexMarks(git ResetGit) error {
	out, err := git(true, nil, "ls-files", "-v", "-z")
	if err != nil {
		return fmt.Errorf("list the marks of the index: %w", err)
	}
	var marked []string
	for entry := range strings.SplitSeq(out, "\x00") {
		tag, rel, ok := strings.Cut(entry, " ")
		if ok && len(tag) == 1 && (unicode.IsLower(rune(tag[0])) || tag == "S") {
			marked = append(marked, rel)
		}
	}
	if len(marked) == 0 {
		return nil
	}
	for _, rel := range marked {
		r.remove("index mark on " + rel)
	}
	if err = r.writePlan(); err != nil {
		return err
	}
	// git update-index acts on only one of these flags in a run.
	for _, flag := range []string{"--no-assume-unchanged", "--no-skip-worktree"} {
		if _, err = git(true, []byte(strings.Join(marked, "\x00")+"\x00"), "update-index", flag, "-z", "--stdin"); err != nil {
			return fmt.Errorf("clear the marks of the index: %w", err)
		}
	}
	return nil
}

// dropReplaceRefs deletes the refs under refs/replace, loose or packed:
// git reads a replaced object in place of the original.
func (r *resetRun) dropReplaceRefs(git ResetGit) error {
	out, err := git(true, nil, "for-each-ref", "--format=%(refname)", "refs/replace/")
	if err != nil {
		return fmt.Errorf("list the replace refs: %w", err)
	}
	refs := strings.Fields(out)
	if len(refs) == 0 {
		return nil
	}
	r.remove(refs...)
	if err = r.writePlan(); err != nil {
		return err
	}
	var input strings.Builder
	for _, ref := range refs {
		input.WriteString("delete " + ref + "\n")
	}
	if _, err = git(true, []byte(input.String()), "update-ref", "--stdin"); err != nil {
		return fmt.Errorf("delete the replace refs: %w", err)
	}
	return nil
}
