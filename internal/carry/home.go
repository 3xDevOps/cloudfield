package carry

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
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
// sandbox mounts no member home.
func HomeView(homePath string, env map[string]string, confined bool, agentLogins []string) (View, error) {
	if !confined {
		return View{}, nil
	}
	v := View{Overlay: true}
	if homePath != "" {
		var err error
		if v.Hidden, err = HiddenHomePaths(homePath, agentLogins); err != nil {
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
// confined sandbox never sees: alwaysHidden but agentLogins, each SSH key
// and socket in .ssh at start, and each git configuration file that
// names a credential helper of its own, holds a URL with a password or
// holds a secret. A path is never followed through a symlink: a symlink on
// the way to one, or one that is a symlink or has another name, fails with
// an error naming the path, as the start must.
func HiddenHomePaths(homePath string, agentLogins []string) ([]string, error) {
	home, err := os.OpenRoot(homePath)
	if err != nil {
		return nil, fmt.Errorf("open the home: %w", err)
	}
	defer func() { _ = home.Close() }()
	keys, err := sshSecrets(home)
	if err != nil {
		return nil, &HideError{Path: ".ssh", Err: err}
	}
	configs, err := secretGitConfigs(home)
	if err != nil {
		return nil, err
	}
	hidden := slices.DeleteFunc(slices.Clone(alwaysHidden), func(rel string) bool { return slices.Contains(agentLogins, rel) })
	hidden = append(append(hidden, keys...), configs...)
	for _, rel := range hidden {
		if err := plainPath(home, rel); err != nil {
			return nil, &HideError{Path: rel, Err: err}
		}
	}
	return hidden, nil
}

// HomeReason is reason.HomeLinks when a path the confined view of the home
// at homePath must hide is linked, or a git configuration file includes one
// outside the home or more than the view reads, as HiddenHomePaths finds;
// such a home starts its sandbox unconfined. It is "" for a home that can be confined
// or for no home, and an error when the home cannot be read.
func HomeReason(homePath string, agentLogins []string) (reason.Reason, error) {
	if homePath == "" {
		return "", nil
	}
	_, err := HiddenHomePaths(homePath, agentLogins)
	if _, linked := errors.AsType[linkError](err); linked {
		return reason.HomeLinks, nil
	}
	return "", err
}

// linkError is a path to hide that a symlink, a non-directory or a second
// name stands in the way of, or a git configuration include the view does
// not read.
type linkError string

func (e linkError) Error() string { return string(e) }

// HideError is a hidden path the start could not hide.
type HideError struct {
	Path string
	Err  error
}

func (e *HideError) Error() string {
	return fmt.Sprintf("hide %s from the carried session: %v", e.Path, e.Err)
}

func (e *HideError) Unwrap() error { return e.Err }

// sshSecrets lists, in .ssh, each id_ file, each file that holds a
// private key and each socket, such as a forwarded agent's.
func sshSecrets(home *os.Root) ([]string, error) {
	info, err := home.Lstat(".ssh")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, linkError("it is not a plain directory")
	}
	dir, err := home.Open(".ssh")
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var secrets []string
	for _, entry := range entries {
		if strings.ContainsRune(entry.Name(), '\n') {
			return nil, fmt.Errorf("the name %q holds a line break", entry.Name())
		}
		rel := ".ssh/" + entry.Name()
		switch {
		case strings.HasPrefix(entry.Name(), "id_"), entry.Type()&fs.ModeSocket != 0:
		case entry.Type().IsRegular():
			key, err := holdsPrivateKey(home, rel)
			if err != nil {
				return nil, err
			}
			if !key {
				continue
			}
		default:
			continue
		}
		secrets = append(secrets, rel)
	}
	slices.Sort(secrets)
	return secrets, nil
}

func holdsPrivateKey(home *os.Root, rel string) (bool, error) {
	data, err := readHead(home, rel)
	return bytes.Contains(data, []byte("PRIVATE KEY-----")), err
}

// readHead reads at most the first 64 KiB of rel, never through a symlink.
func readHead(home *os.Root, rel string) ([]byte, error) {
	info, err := home.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return nil, err
	}
	f, err := home.Open(rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, 64<<10))
}

// secretGitConfigs lists the home's git configuration files, and the files
// beneath the home they include, that name a credential helper other than
// one of git's own, hold a URL with a password, or hold a secret.
func secretGitConfigs(home *os.Root) ([]string, error) {
	var found []string
	seen := map[string]bool{}
	queue := slices.Clone(gitConfigs)
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		if seen[rel] {
			continue
		}
		if len(seen) == maxGitConfigs {
			return nil, &HideError{Path: rel, Err: linkError("it is one git configuration include too many to read")}
		}
		seen[rel] = true
		if err := plainPath(home, rel); err != nil {
			return nil, &HideError{Path: rel, Err: err}
		}
		data, err := readHead(home, rel)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, &HideError{Path: rel, Err: err}
		}
		includes, secret, err := scanGitConfig(rel, data)
		if err != nil {
			return nil, &HideError{Path: rel, Err: err}
		}
		if secret {
			found = append(found, rel)
		}
		queue = append(queue, includes...)
	}
	return found, nil
}

// scanGitConfig returns the files beneath the home that the configuration
// at rel includes, and whether it holds a credential of its own.
func scanGitConfig(rel string, data []byte) (includes []string, secret bool, err error) {
	section := ""
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if userinfoPassword.MatchString(line) {
			secret = true
		}
		if strings.HasPrefix(line, "[") {
			section = strings.ToLower(strings.TrimLeft(line, "["))
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.Trim(strings.TrimSpace(value), `"`)
		switch {
		case key == "helper" && !slices.Contains(gitHelpers, value):
			secret = true
		case key == "path" && strings.HasPrefix(section, "include"):
			inc, ok := includedPath(rel, value)
			if !ok {
				return nil, false, linkError(fmt.Sprintf("it includes %s, outside the home", value))
			}
			includes = append(includes, inc)
		}
	}
	return includes, secret || len(secretscan.Scan(rel, data)) > 0, nil
}

// maxGitConfigs bounds the git configuration files, includes among them,
// a home's view reads.
const maxGitConfigs = 32

// gitHelpers are the credential helpers that keep no credential in the
// configuration itself; an empty one resets the list.
var gitHelpers = []string{"", "store", "cache", "osxkeychain", "libsecret", "manager", "manager-core"}

var userinfoPassword = regexp.MustCompile(`://[^/@\s]*:[^/@\s]*@`)

// includedPath resolves an include.path value of the configuration at rel
// to a path beneath the home; ok is false for one outside it.
func includedPath(rel, value string) (string, bool) {
	var p string
	switch {
	case strings.HasPrefix(value, "~/"):
		p = strings.TrimPrefix(value, "~/")
	case path.IsAbs(value) || strings.HasPrefix(value, "~"):
		return "", false
	default:
		p = path.Join(path.Dir(rel), value)
	}
	p = path.Clean(p)
	return p, p != "." && !strings.HasPrefix(p, "../") && p != ".."
}

// plainPath fails when a directory on the way to rel is not a plain
// directory, or rel is there and is not a plain file with one name or a
// socket.
func plainPath(home *os.Root, rel string) error {
	dir := ""
	parts := strings.Split(rel, "/")
	for _, part := range parts[:len(parts)-1] {
		dir = path.Join(dir, part)
		info, err := home.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return linkError(fmt.Sprintf("~/%s is not a plain directory", dir))
		}
	}
	info, err := home.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() && info.Mode()&fs.ModeSocket == 0 {
		return linkError("it is not a plain file")
	}
	if otherNames(info) {
		return linkError("it has another name in the home")
	}
	return nil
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
