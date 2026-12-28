// Package cli is the cloudfield command's SSH client: it dials the linked
// server, opens the control and attach/setup subsystems, and stores the
// local linked-server config.
package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

// Config is the local linked-server configuration written by `cloudfield link`.
type Config struct {
	Addr string `json:"addr"`
	User string `json:"user,omitempty"`
	// Repo is the clone linked last, the one the dashboard's sync, push
	// and pull use. A config written before Repos existed has only this.
	Repo string `json:"repo,omitempty"`
	// Repos are the linked clones, one per workspace, across every server
	// this computer links: workspace ids are unique, so no link owns them
	// and relinking keeps them.
	Repos      []LinkedRepo `json:"repos,omitempty"`
	KnownHosts string       `json:"known_hosts,omitempty"`
	// EdgeURL and ServerID link the server through an edge. With ServerID
	// set, the host key must derive it on every path, Addr (when set) is
	// dialed before the edge, and the device key authenticates.
	EdgeURL  string `json:"edge_url,omitempty"`
	ServerID string `json:"server_id,omitempty"`
	// TailnetAddr is the direct route the server announced at link time,
	// on its tailnet, which a link with a server id and no Addr tries
	// before the edge.
	TailnetAddr string `json:"tailnet_addr,omitempty"`
	// Links are the named server profiles saved by `cloudfield link --name`.
	// The top-level fields stay the default link, so config files written
	// before this field existed parse and re-save unchanged.
	Links []NamedLink `json:"links,omitempty"`
	// GUIServer is the named link `cloudfield gui` serves when started without
	// --server; the dashboard's server switch sets it, empty for the
	// default link.
	GUIServer string `json:"gui_server,omitempty"`
	// AutoUpdate is "off" when `cfd update --auto off` turned automatic
	// updates off; AutoUpdates reads it.
	AutoUpdate string `json:"auto_update,omitempty"`
	// Active is the profile name this process runs on, set by Named and
	// never persisted: the file's top-level fields are always the default
	// link, whichever profile a given `cloudfield gui --server` serves.
	Active string `json:"-"`
}

// NoAutoUpdateEnv turns automatic updates off when set to a non-empty value.
const NoAutoUpdateEnv = "CLOUDFIELD_NO_AUTO_UPDATE"

// AutoUpdates reports whether the config lets a client its server refuses
// as too old update itself. The default is on.
func (c Config) AutoUpdates() bool { return c.AutoUpdate != "off" }

// AutoUpdateOffEnv is the set variable that turns automatic updates off,
// empty when there is none.
func AutoUpdateOffEnv() string {
	for _, name := range []string{NoAutoUpdateEnv, selfupdate.OptOutEnv} {
		if envname.Getenv(name) != "" {
			return envname.SetName(os.Getenv, name)
		}
	}
	return ""
}

type LinkedRepo struct {
	WorkspaceID string `json:"workspace_id"`
	Path        string `json:"path"`
}

// A clone has one cloudfield remote, so the entry replaces any other for that
// workspace or path; cfg's Repos slice is never mutated.
func WithRepo(cfg Config, workspaceID, path string) Config {
	repos := slices.DeleteFunc(slices.Clone(cfg.Repos), func(r LinkedRepo) bool {
		return r.WorkspaceID == workspaceID || r.Path == path
	})
	cfg.Repos = append(repos, LinkedRepo{WorkspaceID: workspaceID, Path: path})
	return cfg
}

// NamedLink is one saved server profile. Empty fields fall back to the
// top-level defaults when the profile is selected.
type NamedLink struct {
	Name       string `json:"name"`
	Addr       string `json:"addr"`
	User       string `json:"user,omitempty"`
	Repo       string `json:"repo,omitempty"`
	KnownHosts string `json:"known_hosts,omitempty"`
	// EdgeURL and ServerID are this profile's own and never inherited: a
	// server id pins one server, so borrowing the default link's would
	// refuse this profile's server, and an edge profile does not borrow
	// the default link's address either.
	EdgeURL     string `json:"edge_url,omitempty"`
	ServerID    string `json:"server_id,omitempty"`
	TailnetAddr string `json:"tailnet_addr,omitempty"`
}

// Named returns c with the named link's non-empty fields overlaid on the
// top-level defaults, and Active set to the name. The second result is
// false when no link carries that name.
func (c Config) Named(name string) (Config, bool) {
	for _, l := range c.Links {
		if l.Name != name {
			continue
		}
		out := c
		out.Active = name
		if l.Addr != "" {
			out.Addr = l.Addr
		}
		if l.User != "" {
			out.User = l.User
		}
		if l.Repo != "" {
			out.Repo = l.Repo
		}
		if l.KnownHosts != "" {
			out.KnownHosts = l.KnownHosts
		}
		out.EdgeURL, out.ServerID, out.TailnetAddr = l.EdgeURL, l.ServerID, l.TailnetAddr
		if l.ServerID != "" {
			out.Addr = l.Addr
		}
		return out, true
	}
	return Config{}, false
}

// UpsertLink returns cfg with l added to Links, replacing any existing
// entry of the same name. cfg's own Links slice is never mutated.
func UpsertLink(cfg Config, l NamedLink) Config {
	links := make([]NamedLink, len(cfg.Links), len(cfg.Links)+1)
	copy(links, cfg.Links)
	for i := range links {
		if links[i].Name == l.Name {
			links[i] = l
			cfg.Links = links
			return cfg
		}
	}
	cfg.Links = append(links, l)
	return cfg
}

// ByServerID returns the link, default or named, whose server id is id.
func (c Config) ByServerID(id string) (Config, bool) {
	if c.ServerID == id {
		return c, true
	}
	for _, l := range c.Links {
		if l.ServerID == id {
			return c.Named(l.Name)
		}
	}
	return Config{}, false
}

// GitHost is the host a git remote URL names for this link: the logical
// edge host when the link has a server id, so git reaches it through
// cloudfield edge-ssh, and the address otherwise.
func (c Config) GitHost() string {
	if c.ServerID != "" {
		return EdgeHost(c.ServerID)
	}
	return c.Addr
}

// MovedGitURL is rawURL, a git remote of the link prev, on the git host
// of c. The second result is false when rawURL is not a remote of prev
// or c names the same host: a link that gains a server id moves its
// remotes from the address to the logical edge host.
func (c Config) MovedGitURL(prev Config, rawURL string) (string, bool) {
	if c.GitHost() == prev.GitHost() {
		return "", false
	}
	workspace, ok := prev.GitURLWorkspace(rawURL)
	if !ok {
		return "", false
	}
	return GitURL(c.User, c.GitHost(), workspace), true
}

// GitURLWorkspace returns the workspace id rawURL names when it is an ssh
// URL on c's git host. The user is not compared, because the server ignores
// it, and an edge link's host may carry either edge domain.
func (c Config) GitURLWorkspace(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "ssh" {
		return "", false
	}
	if c.ServerID != "" {
		if id, ok := ServerIDFromEdgeHost(u.Host); !ok || id != c.ServerID {
			return "", false
		}
	} else if c.Addr == "" || u.Host != c.Addr {
		return "", false
	}
	workspace := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), ".git")
	return workspace, workspace != ""
}

func (c Config) user() string {
	if c.User != "" {
		return c.User
	}
	return "cloudfield"
}

func (c Config) knownHostsPath() string {
	if c.KnownHosts != "" {
		return c.KnownHosts
	}
	return defaultPath(".ssh", "known_hosts")
}

// ConfigDirEnv names the directory that holds config.json when set,
// ahead of the platform lookup. It is one variable on every platform,
// where os.UserConfigDir reads HOME on macOS, XDG_CONFIG_HOME on Linux,
// and AppData on Windows; tests set it so the file they write never
// depends on which of those their platform consults.
const ConfigDirEnv = "CLOUDFIELD_CONFIG_DIR"

// Path is the linked-server config file: $CLOUDFIELD_CONFIG_DIR/cloudfield/config.json
// when that variable is set, otherwise ~/.config/cloudfield/config.json on
// Linux, ~/Library/Application Support/cloudfield/config.json on macOS, and
// %AppData%\cloudfield\config.json on Windows. A cloudfield directory beside
// cloudfield is used instead when it exists. Neither is ever moved, because an
// older CLI on the same machine reads only cloudfield.
func Path() (string, error) {
	dir := envname.Getenv(ConfigDirEnv)
	if dir == "" {
		var err error
		if dir, err = os.UserConfigDir(); err != nil {
			return "", fmt.Errorf("cli: config dir: %w", err)
		}
	}
	name := "cloudfield"
	if hasDir(dir, "cloudfield") {
		name = "cloudfield"
	}
	return filepath.Join(dir, name, "config.json"), nil
}

// hasDir reports whether dir holds a directory named exactly name. A
// case-insensitive volume would let Stat find "Cloudfield", the directory
// another program may own, so the entries are compared byte for byte.
func hasDir(dir, name string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil || !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == name }) {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && info.IsDir()
}

// Dir is the directory that holds config.json, the device key and the
// device tokens.
func Dir() (string, error) {
	path, err := Path()
	if err != nil {
		return "", err
	}
	return filepath.Dir(path), nil
}

// ErrNotLinked reports that no local server link has been saved.
var ErrNotLinked error = notLinkedError{}

type notLinkedError struct{}

func (notLinkedError) Error() string {
	name := SelfCommand()
	return "not linked; run " + name + " login, then " + name + " servers, or " + name + " link --claim <code> for a server you set up"
}

// Load reads the linked-server config. Missing files surface as a
// "not linked" error.
func Load() (Config, error) {
	path, err := Path()
	if err != nil {
		return Config{}, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, ErrNotLinked
		}
		return Config{}, fmt.Errorf("cli: read config: %w", err)
	}
	return Parse(path, body)
}

// Parse decodes body, the contents of the config file at path, as Load does.
func Parse(path string, body []byte) (Config, error) {
	var cfg Config
	if err := json.Unmarshal(body, &cfg); err != nil {
		return Config{}, fmt.Errorf("cli: parse config: %w", err)
	}
	if cfg.Addr == "" && cfg.ServerID == "" {
		return Config{}, fmt.Errorf("cli: config %s has no addr", path)
	}
	return cfg, nil
}

// LinkedEdges are the edge URLs the saved links name, the default link's
// first, none when nothing is linked.
func LinkedEdges() ([]string, error) {
	cfg, err := Saved()
	if err != nil {
		return nil, err
	}
	var edges []string
	if cfg.EdgeURL != "" {
		edges = append(edges, cfg.EdgeURL)
	}
	for _, l := range cfg.Links {
		if l.EdgeURL != "" {
			edges = append(edges, l.EdgeURL)
		}
	}
	return edges, nil
}

// Saved is the saved config, the zero Config when there is none. Unlike
// Load it takes a config with named links only.
func Saved() (Config, error) {
	path, err := Path()
	if err != nil {
		return Config{}, err
	}
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("cli: read config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(body, &cfg); err != nil {
		return Config{}, fmt.Errorf("cli: parse config: %w", err)
	}
	return cfg, nil
}

// Save writes cfg to the linked-server config path (directory 0700, file 0600).
func Save(cfg Config) error {
	path, err := Path()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("cli: create config dir: %w", err)
	}
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(body, '\n'), 0o600); err != nil {
		return fmt.Errorf("cli: write config: %w", err)
	}
	return nil
}

// SaveLink is Save for a link made from a config read before a call to a
// server: the automatic-updates setting can have changed since, so the one
// on disk stays.
func SaveLink(cfg Config) error {
	if current, err := Saved(); err == nil {
		cfg.AutoUpdate = current.AutoUpdate
	}
	return Save(cfg)
}

func defaultPath(elems ...string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(append([]string{home}, elems...)...)
}
