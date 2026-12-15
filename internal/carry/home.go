package carry

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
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

// View is what a sandbox's start changes for its confinement.
type View struct {
	// Overlay is true when the home is an overlay, as at Isolated.
	Overlay bool
	// Emptied names the variables set empty.
	Emptied []string
}

// HomeView applies a sandbox's confinement to env. An unconfined sandbox
// gets the zero View and env unchanged.
func HomeView(env map[string]string, confined bool) (View, error) {
	if !confined {
		return View{}, nil
	}
	v := View{Overlay: true, Emptied: ClearForgeTokens(env)}
	if err := RouteGitHubThroughEndpoint(env); err != nil {
		return View{}, err
	}
	return v, nil
}

// LoginReason is reason.HomeLinks when one of logins, relative to the home
// at homePath, is a symlink, lies under one, or is not a regular file: a
// confined start writes each through by its path. It is "" for no home and
// for logins the home does not hold. The line it returns names the login.
func LoginReason(homePath string, logins []string) (reason.Reason, string, error) {
	if homePath == "" {
		return "", "", nil
	}
	root, err := os.OpenRoot(homePath)
	if err != nil {
		return "", "", fmt.Errorf("open the home: %w", err)
	}
	defer func() { _ = root.Close() }()
	for _, rel := range logins {
		plain, err := plainFile(root, rel)
		if err != nil {
			return "", "", fmt.Errorf("read ~/%s: %w", rel, err)
		}
		if !plain {
			return reason.HomeLinks, "File: ~/" + rel, nil
		}
	}
	return "", "", nil
}

// plainFile reports whether rel in root is absent or a regular file reached
// through directories alone.
func plainFile(root *os.Root, rel string) (bool, error) {
	parts := strings.Split(rel, "/")
	for i := range parts {
		info, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if i < len(parts)-1 && !info.IsDir() || i == len(parts)-1 && !info.Mode().IsRegular() {
			return false, nil
		}
	}
	return true, nil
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
