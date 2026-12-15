package carry

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/carry/credscan"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/secretscan"
)

// ForgeTokenVariables are set empty in a confined sandbox, whatever the
// workspace or the image sets: the forge's tokens and host, and the
// variables that would point git or gh at a credential store or prompt of
// their own.
var ForgeTokenVariables = []string{
	"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST",
	"GH_CONFIG_DIR", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "GIT_ASKPASS", "SSH_ASKPASS", "SSH_AUTH_SOCK",
}

// alwaysHidden are hidden from a confined sandbox's home whether or not the
// home holds them at start: gh's login, git's credential stores and the
// sockets of its credential cache, netrc files, and the Copilot CLI's
// login.
var alwaysHidden = []string{
	".config/gh/hosts.yml", ".git-credentials", ".config/git/credentials",
	".git-credential-cache/socket", ".cache/git/credential/socket",
	".netrc", "_netrc", ".copilot/config.json",
}

// hiddenDirs are directories a confined sandbox never sees, whole: SSH and
// GnuPG keys and agent sockets, and the Cloudfield client's own login.
var hiddenDirs = []string{".ssh", ".gnupg", ".config/cloudfield", ".config/aether"}

// gitConfigs are the git configuration files of a home; each may include
// more.
var gitConfigs = []string{".gitconfig", ".config/git/config"}

// View is what a sandbox's start changes for its confinement.
type View struct {
	// Overlay is true when the home is an overlay, as at Isolated.
	Overlay bool
	// Hidden are the home's paths the sandbox never sees.
	Hidden []string
	// Emptied names the variables set empty.
	Emptied []string
}

// HomeView applies a sandbox's confinement to env and returns the view of
// the member home at homePath it starts with. agentLogins are the agent's
// own login files, relative to the home, which stay in view. An unconfined
// sandbox gets the zero View and env unchanged. homePath is empty when the
// sandbox mounts no member home; upper is as HiddenHomePaths takes it.
func HomeView(homePath, upper string, env map[string]string, confined bool, agentLogins []string) (View, error) {
	if !confined {
		return View{}, nil
	}
	v := View{Overlay: true}
	if homePath != "" {
		var err error
		if v.Hidden, err = HiddenHomePaths(homePath, upper, agentLogins); err != nil {
			return View{}, err
		}
	}
	v.Emptied = ClearForgeTokens(env)
	if err := RouteGitHubThroughEndpoint(env); err != nil {
		return View{}, err
	}
	return v, nil
}

// HiddenHomePaths lists the paths of the member home at homePath that a
// confined sandbox never sees: alwaysHidden but agentLogins, hiddenDirs,
// and each git configuration file credscan.GitConfigs finds a credential
// in. A path is never followed through a symlink: a symlink on the way to
// one, one that is a symlink or has another name, or a git configuration
// include that is not read fails with a *HideError wrapping a
// *credscan.Unreadable. upper is the upper layer of the home's overlay that
// earlier starts of the sandbox left, or "" for none: the paths are found
// in the view the overlay shows, with a placeholder an earlier start left
// read as the home's own file, and a hidden directory in the overlay hidden
// too. Links the session left in upper are removed first, as openHome
// does with reset.
func HiddenHomePaths(homePath, upper string, agentLogins []string) ([]string, error) {
	return hiddenHomePaths(homePath, upper, agentLogins, true)
}

func hiddenHomePaths(homePath, upper string, agentLogins []string, reset bool) ([]string, error) {
	h, err := openHome(homePath, upper, reset)
	if err != nil {
		return nil, err
	}
	defer h.close()
	lower, tree := h.lower, h.tree
	inOverlay := map[string]bool{}
	if h.upper != nil {
		for _, rel := range hiddenDirs {
			if _, dirErr := h.upper.Lstat(rel); dirErr == nil {
				inOverlay[rel] = !slices.Contains(h.left, rel)
			} else if !errors.Is(dirErr, fs.ErrNotExist) && !errors.Is(dirErr, syscall.ENOTDIR) {
				return nil, fmt.Errorf("read %s in the home overlay: %w", rel, dirErr)
			}
		}
	}
	hidden := slices.DeleteFunc(slices.Clone(alwaysHidden), func(rel string) bool { return slices.Contains(agentLogins, rel) })
	for _, rel := range hidden {
		if err = credscan.PlainPath(tree, rel); err != nil {
			return nil, &HideError{Path: rel, Err: err}
		}
	}
	var dirs []string
	for _, rel := range hiddenDirs {
		held, dirErr := hiddenDir(lower, rel)
		if dirErr != nil {
			return nil, &HideError{Path: rel, Err: dirErr}
		}
		if held || inOverlay[rel] {
			dirs = append(dirs, rel)
		}
	}
	configs, err := credscan.GitConfigs(tree, gitConfigs, true)
	if err != nil {
		rel := gitConfigs[0]
		if u, ok := errors.AsType[*credscan.Unreadable](err); ok {
			rel = u.Path
		}
		return nil, &HideError{Path: rel, Err: err}
	}
	return append(append(hidden, dirs...), configs...), nil
}

// HomeReason is reason.HomeLinks when HiddenHomePaths finds a path of the
// home at homePath, with upper, unreadable, or one of tokenFiles is, and
// reason.HomeToken when one of tokenFiles sets one of tokenVariables or
// holds a forge token; such a home starts its sandbox
// unconfined. file is the path, relative to the home, that gave the reason.
// The reason is "" for a home that can be confined or for no home, and the
// error is set when the home cannot be read. reset is as openHome takes it:
// false while a sandbox has the overlay mounted.
func HomeReason(homePath, upper string, agentLogins []string, reset bool) (why reason.Reason, file string, err error) {
	if homePath == "" {
		return "", "", nil
	}
	_, err = hiddenHomePaths(homePath, upper, agentLogins, reset)
	if err == nil {
		err = scanTokenFiles(homePath, upper, reset)
	}
	if linked, ok := errors.AsType[*credscan.Unreadable](err); ok {
		return reason.HomeLinks, linked.Path, nil
	}
	if token, ok := errors.AsType[*homeTokenError](err); ok {
		return reason.HomeToken, token.path, nil
	}
	return "", "", err
}

// tokenFiles are the home files read for a forge token: shell startup
// files, package and image registry logins, and agent settings that can
// set an MCP server's environment. None of them is hidden.
var tokenFiles = []string{
	".bashrc", ".bash_profile", ".bash_login", ".profile",
	".zshenv", ".zprofile", ".zshrc", ".zlogin", ".config/fish/config.fish",
	".npmrc", ".docker/config.json",
	".claude.json", ".claude/settings.json", ".codex/config.toml",
	".config/opencode/opencode.json", ".config/opencode/opencode.jsonc",
	".gemini/settings.json", ".gemini/.env", ".copilot/mcp-config.json",
}

// homeTokenError is the token file, relative to the home, that sets a forge
// token variable or holds a forge token.
type homeTokenError struct{ path string }

func (e *homeTokenError) Error() string { return e.path + ": a home file sets a forge token" }

// tokenVariables are the ForgeTokenVariables a token file must not set: all
// but SSH_AUTH_SOCK.
var tokenVariables = slices.DeleteFunc(slices.Clone(ForgeTokenVariables), func(name string) bool { return name == "SSH_AUTH_SOCK" })

// tokenAssignment matches a tokenVariables name given a value: NAME=v,
// NAME: v and "NAME": "v" in a shell, dotenv, JSON or TOML file, and fish's
// set -x NAME v or csh's setenv NAME v.
var tokenAssignment = regexp.MustCompile(`\b(?:` + strings.Join(tokenVariables, "|") + `)\b["']?[ \t]*[:=][ \t]*["']?[^"'\s,}-]|(?:\bset[ \t]+-\S*x\S*|\bsetenv)[ \t]+(?:` + strings.Join(tokenVariables, "|") + `)[ \t]+\S`)

// scanTokenFiles is a *homeTokenError when one of tokenFiles, read in the view
// the overlay over the home shows, sets one of tokenVariables or holds
// a forge token, and a *credscan.Unreadable when one cannot be read whole
// without following a symlink.
func scanTokenFiles(homePath, upper string, reset bool) error {
	h, err := openHome(homePath, upper, reset)
	if err != nil {
		return err
	}
	defer h.close()
	for _, rel := range tokenFiles {
		if err := credscan.PlainPath(h.tree, rel); err != nil {
			return err
		}
		data, err := credscan.ReadWhole(h.tree, rel)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if tokenAssignment.Match(data) || forgeToken(string(data)) {
			return &homeTokenError{path: rel}
		}
	}
	return nil
}

// home is a member home opened for reading: lower, the overlay's upper
// layer when there is one, and the tree the overlay shows.
type home struct {
	lower, upper *os.Root
	left         []string
	tree         credscan.Tree
}

func (h home) close() {
	_ = h.lower.Close()
	if h.upper != nil {
		_ = h.upper.Close()
	}
}

// openHome opens the home at homePath with the overlay layer upper, "" or
// absent for none; a placeholder an earlier start left reads as the
// home's own file. With reset, resetOverlayLinks runs on upper first; a
// caller passes it only when no sandbox has the overlay mounted.
func openHome(homePath, upper string, reset bool) (home, error) {
	lower, err := os.OpenRoot(homePath)
	if err != nil {
		return home{}, fmt.Errorf("open the home: %w", err)
	}
	h := home{lower: lower, tree: lower}
	if upper == "" {
		return h, nil
	}
	top, err := os.OpenRoot(upper)
	if errors.Is(err, fs.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		_ = lower.Close()
		return home{}, fmt.Errorf("open the home overlay: %w", err)
	}
	h.upper = top
	if h.left, err = runtime.HiddenLeftovers(filepath.Dir(upper)); err != nil {
		h.close()
		return home{}, err
	}
	if reset {
		if err = resetOverlayLinks(top); err != nil {
			h.close()
			return home{}, err
		}
	}
	h.tree = credscan.Layers{Upper: top, Lower: lower, Lowered: h.left}
	return h, nil
}

// resetOverlayLinks removes from the overlay's upper layer each symlink at,
// or on the way to, a path a confined start hides or reads, and a second
// name at one of those paths. The session wrote them; only a link goes, and
// the home itself is never changed.
func resetOverlayLinks(upper *os.Root) error {
	paths := slices.Concat(alwaysHidden, hiddenDirs, gitConfigs, tokenFiles)
	for _, rel := range paths {
		parts := strings.Split(rel, "/")
		for i := range parts {
			p := strings.Join(parts[:i+1], "/")
			info, err := upper.Lstat(p)
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			if err != nil {
				return fmt.Errorf("read %s in the home overlay: %w", p, err)
			}
			last := i == len(parts)-1
			link := info.Mode()&fs.ModeSymlink != 0 || last && info.Mode().IsRegular() && credscan.OtherNames(info)
			if link {
				if err = upper.Remove(p); err != nil {
					return fmt.Errorf("remove %s from the home overlay: %w", p, err)
				}
				break
			}
			if !info.IsDir() {
				break
			}
		}
	}
	return nil
}

// HideError is a hidden path the start could not hide.
type HideError struct {
	Path string
	Err  error
}

func (e *HideError) Error() string {
	return fmt.Sprintf("hide %s from the carried session: %v", e.Path, e.Err)
}

func (e *HideError) Unwrap() error { return e.Err }

// hiddenDir reports whether the home holds rel, a directory hidden whole.
// A file in a hidden directory is hidden under every name it has.
func hiddenDir(root *os.Root, rel string) (bool, error) {
	parts := strings.Split(rel, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, &credscan.Unreadable{Path: rel, Why: p + " is not a plain directory"}
		}
	}
	err := fs.WalkDir(root.FS(), rel, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if credscan.OtherNames(info) {
			return &credscan.Unreadable{Path: name, Why: "it has another name in the home"}
		}
		return nil
	})
	return err == nil, err
}

// ClearForgeTokens sets empty, in env, the ForgeTokenVariables and every
// other variable whose value the secret scanner finds a forge token in or
// cannot read, and returns the names it emptied, sorted.
func ClearForgeTokens(env map[string]string) []string {
	var emptied []string
	for _, name := range slices.Sorted(maps.Keys(env)) {
		if env[name] != "" && !slices.Contains(ForgeTokenVariables, name) && forgeToken(env[name]) {
			env[name] = ""
			emptied = append(emptied, name)
		}
	}
	for _, name := range ForgeTokenVariables {
		if env[name] != "" {
			emptied = append(emptied, name)
		}
		env[name] = ""
	}
	slices.Sort(emptied)
	return emptied
}

func forgeToken(value string) bool {
	for _, f := range secretscan.Scan("", []byte(value)) {
		if f.Kind == "scanner unavailable" || strings.HasPrefix(f.Kind, "github-") || strings.HasPrefix(f.Kind, "gitlab-") || strings.HasPrefix(f.Kind, "bitbucket-") {
			return true
		}
	}
	return false
}

// EmptiedNote is the timeline note a confined start writes.
func EmptiedNote(emptied []string) string {
	note := "Carried: this session started without your GitHub login."
	if len(emptied) > 0 {
		note += " Emptied: " + strings.Join(emptied, ", ") + "."
	}
	return note
}

// RouteGitHubThroughEndpoint adds to env, after any GIT_CONFIG_COUNT entries
// env holds already, the git configuration that drops every credential
// helper configured before it and sends clones and fetches of
// https://github.com/ through the endpoint.
func RouteGitHubThroughEndpoint(env map[string]string) error {
	n := 0
	if count := env["GIT_CONFIG_COUNT"]; count != "" {
		var err error
		if n, err = strconv.Atoi(count); err != nil || n < 0 {
			return fmt.Errorf("GIT_CONFIG_COUNT is %q, not a count", count)
		}
	}
	for _, kv := range [][2]string{
		{"credential.helper", ""},
		{"url.http://" + GitHost + "/github.com/.insteadOf", "https://github.com/"},
	} {
		i := strconv.Itoa(n)
		env["GIT_CONFIG_KEY_"+i], env["GIT_CONFIG_VALUE_"+i] = kv[0], kv[1]
		n++
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(n)
	return nil
}
