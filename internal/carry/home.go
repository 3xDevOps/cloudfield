package carry

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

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
// confined sandbox never sees: alwaysHidden but agentLogins, .ssh whole,
// and each git configuration file credscan.GitConfigs finds a credential
// in. A path is never followed through a symlink: a symlink on the way to
// one, one that is a symlink or has another name, or a git configuration
// include that is not read fails with a *HideError wrapping a
// *credscan.Unreadable. upper is the upper layer of the home's overlay that
// earlier starts of the sandbox left, or "" for none: the paths are found
// in the view the overlay shows, with a placeholder an earlier start left
// read as the home's own file, and .ssh in the overlay hidden too.
func HiddenHomePaths(homePath, upper string, agentLogins []string) ([]string, error) {
	lower, err := os.OpenRoot(homePath)
	if err != nil {
		return nil, fmt.Errorf("open the home: %w", err)
	}
	defer func() { _ = lower.Close() }()
	var home credscan.Tree = lower
	var overlaySSH bool
	if upper != "" {
		top, openErr := os.OpenRoot(upper)
		switch {
		case openErr == nil:
			defer func() { _ = top.Close() }()
			left, leftErr := runtime.HiddenLeftovers(filepath.Dir(upper))
			if leftErr != nil {
				return nil, leftErr
			}
			home = credscan.Layers{Upper: top, Lower: lower, Lowered: left}
			if _, sshErr := top.Lstat(".ssh"); sshErr == nil {
				overlaySSH = !slices.Contains(left, ".ssh")
			} else if !errors.Is(sshErr, fs.ErrNotExist) {
				return nil, fmt.Errorf("read .ssh in the home overlay: %w", sshErr)
			}
		case !errors.Is(openErr, fs.ErrNotExist):
			return nil, fmt.Errorf("open the home overlay: %w", openErr)
		}
	}
	hidden := slices.DeleteFunc(slices.Clone(alwaysHidden), func(rel string) bool { return slices.Contains(agentLogins, rel) })
	for _, rel := range hidden {
		if err = credscan.PlainPath(home, rel); err != nil {
			return nil, &HideError{Path: rel, Err: err}
		}
	}
	ssh, err := sshDir(lower)
	if err != nil {
		return nil, &HideError{Path: ".ssh", Err: err}
	}
	if ssh == nil && overlaySSH {
		ssh = []string{".ssh"}
	}
	configs, err := credscan.GitConfigs(home, gitConfigs, true)
	if err != nil {
		rel := gitConfigs[0]
		if u, ok := errors.AsType[*credscan.Unreadable](err); ok {
			rel = u.Path
		}
		return nil, &HideError{Path: rel, Err: err}
	}
	return append(append(hidden, ssh...), configs...), nil
}

// HomeReason is reason.HomeLinks when HiddenHomePaths finds a path of the
// home at homePath, with upper, unreadable; such a home starts its sandbox
// unconfined. It is "" for a home that can be confined or for no home, and
// an error when the home cannot be read.
func HomeReason(homePath, upper string, agentLogins []string) (reason.Reason, error) {
	if homePath == "" {
		return "", nil
	}
	_, err := HiddenHomePaths(homePath, upper, agentLogins)
	if _, linked := errors.AsType[*credscan.Unreadable](err); linked {
		return reason.HomeLinks, nil
	}
	return "", err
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

// sshDir is .ssh, hidden whole, when the home holds it. A file in it
// with a second name elsewhere would stay in view there.
func sshDir(home *os.Root) ([]string, error) {
	info, err := home.Lstat(".ssh")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &credscan.Unreadable{Path: ".ssh", Why: "it is not a plain directory"}
	}
	err = fs.WalkDir(home.FS(), ".ssh", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if credscan.OtherNames(info) {
			return &credscan.Unreadable{Path: rel, Why: "it has another name in the home"}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return []string{".ssh"}, nil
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
