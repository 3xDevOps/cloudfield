package carry

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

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

// maxLoginBytes bounds a login file LoginReason reads.
const maxLoginBytes = 1 << 20

// LoginReason is why the logins, relative to the home at homePath, cannot
// be written through to a confined sandbox, with a line naming the login:
// reason.AccountDirLogin for a directory, reason.HomeLinks for a symlink,
// one under a symlink, another type, a file with another name, or one that
// cannot be read or is larger than maxLoginBytes, with the error, and
// reason.AgentForgeLogin for a file holding a forge token. It is "" for
// no home and for logins the home does not hold.
func LoginReason(homePath string, logins []string) (reason.Reason, string) {
	if homePath == "" {
		return "", ""
	}
	root, err := os.OpenRoot(homePath)
	if err != nil {
		return reason.HomeLinks, "Detail: open the home: " + err.Error()
	}
	defer func() { _ = root.Close() }()
	for _, rel := range logins {
		why, err := loginReason(root, rel)
		if err != nil {
			return reason.HomeLinks, "Detail: read ~/" + rel + ": " + err.Error()
		}
		if why != "" {
			return why, "File: ~/" + rel
		}
	}
	return "", ""
}

func loginReason(root *os.Root, rel string) (reason.Reason, error) {
	parts := strings.Split(rel, "/")
	for i := range parts {
		info, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return "", nil
		case err != nil:
			return "", err
		case i < len(parts)-1 && !info.IsDir():
			return reason.HomeLinks, nil
		case i < len(parts)-1:
		case info.IsDir():
			return reason.AccountDirLogin, nil
		case !info.Mode().IsRegular():
			return reason.HomeLinks, nil
		}
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || hasOtherNames(info) {
		return reason.HomeLinks, nil
	}
	content, err := io.ReadAll(io.LimitReader(f, maxLoginBytes+1))
	if err != nil {
		return "", err
	}
	if len(content) > maxLoginBytes {
		return "", fmt.Errorf("larger than %d bytes", maxLoginBytes)
	}
	if forgeToken(string(content)) {
		return reason.AgentForgeLogin, nil
	}
	return "", nil
}

func hasOtherNames(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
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
