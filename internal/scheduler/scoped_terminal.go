package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/carry/credscan"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/secretscan"
)

// terminalCredentials are hidden from a scoped environment terminal beside
// the agents' logins: gh's login, git's credential stores and the sockets
// of its credential cache, netrc files, SSH and GnuPG keys and agent
// sockets, the Cloudfield client's own login, Claude Code's Anthropic
// Console sign-in, and where the container, package, cloud and forge tools
// named keep a login. A scoped session's home holds none of them either.
var terminalCredentials = []string{
	memberhome.AnthropicProfileDir,
	".config/gh/hosts.yml", ".git-credentials", ".config/git/credentials",
	".git-credential-cache/socket", ".cache/git/credential/socket",
	".netrc", "_netrc", ".copilot/config.json",
	".ssh", ".gnupg", ".config/cloudfield", ".config/aether",
	".docker/config.json", ".npmrc", ".yarnrc.yml", ".pypirc", ".cargo/credentials.toml", ".cargo/credentials", ".gem/credentials",
	".aws", ".azure", ".config/gcloud", ".kube/config", ".terraform.d/credentials.tfrc.json", ".config/glab-cli", ".config/hub",
}

// gitConfigs are the git configuration files of a home; each may include
// more.
var gitConfigs = []string{".gitconfig", ".config/git/config"}

// maxHiddenEntries bounds the entries of one hidden directory hideable
// reads.
const maxHiddenEntries = 50000

var (
	gitConfigSection  = regexp.MustCompile(`(?im)^\s*\[\s*(credential|http|url|include|includeif)\b`)
	gitConfigUserinfo = regexp.MustCompile(`://[^/\s@:]+:[^/\s@]+@`)
	gitConfigPath     = regexp.MustCompile(`(?im)^\s*(?:\[[^\]\n]*\]\s*)?path\s*=[ \t]*(.*)$`)
)

// gitConfigValue is the value git reads from raw, the text after a key's
// "=": up to a comment, with quotes and the escapes inside them removed.
// ok is false for a value that does not end on its line.
func gitConfigValue(raw string) (value string, ok bool) {
	var b strings.Builder
	quoted := false
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case c == '\\':
			if i++; i == len(raw) {
				return "", false
			}
			switch raw[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			default:
				b.WriteByte(raw[i])
			}
		case c == '"':
			quoted = !quoted
		case !quoted && (c == '#' || c == ';'):
			return strings.TrimRight(b.String(), " \t\r"), true
		default:
			b.WriteByte(c)
		}
	}
	return strings.TrimRight(b.String(), " \t\r"), !quoted
}

// gitConfigSecret reports whether a git configuration file may hold or
// name a credential: it has a credential, HTTP, URL rewrite or include
// section, a URL with a password, or anything the secret scanner finds.
func gitConfigSecret(data []byte) bool {
	return gitConfigSection.Match(data) || gitConfigUserinfo.Match(data) || len(secretscan.Scan("", data)) > 0
}

// readGitConfig reads the git configuration file rel in root, nil when it
// is not there. One larger than credscan.MaxGitConfigSize is an error.
func readGitConfig(root *os.Root, rel string) ([]byte, error) {
	f, err := root.Open(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, credscan.MaxGitConfigSize+1))
	if err == nil && len(data) > credscan.MaxGitConfigSize {
		err = errors.New("it is too large to read whole")
	}
	return data, err
}

// gitConfigHidden lists, of the git configuration files of the home in
// root, the ones gitConfigSecret reports, and every file of the home one
// of them includes, whatever it holds. home is the home's path in the
// terminal, which an include may name. An include whose path cannot be
// read as git reads it is an error.
func gitConfigHidden(root *os.Root, home string) ([]string, error) {
	var hidden []string
	queue, seen := slices.Clone(gitConfigs), map[string]bool{}
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		if seen[rel] {
			continue
		}
		if seen[rel] = true; len(seen) > credscan.MaxGitConfigs {
			return nil, fmt.Errorf("~/%s is one git configuration include too many to read", rel)
		}
		data, err := readGitConfig(root, rel)
		if err != nil {
			return nil, fmt.Errorf("read ~/%s: %w", rel, err)
		}
		included := !slices.Contains(gitConfigs, rel)
		if included || gitConfigSecret(data) {
			hidden = append(hidden, rel)
		}
		for _, m := range gitConfigPath.FindAllSubmatch(data, -1) {
			inc, ok := gitConfigValue(string(m[1]))
			if !ok {
				return nil, fmt.Errorf("~/%s has a path that does not end on its line", rel)
			}
			switch {
			case strings.HasPrefix(inc, "~/"):
				inc = inc[2:]
			case strings.HasPrefix(inc, home+"/"):
				inc = inc[len(home)+1:]
			case path.IsAbs(inc):
				continue
			default:
				inc = path.Join(path.Dir(rel), inc)
			}
			if inc = path.Clean(inc); inc != "." && filepath.IsLocal(inc) {
				queue = append(queue, inc)
			}
		}
	}
	return hidden, nil
}

// hideable is an error when the file service, which hides the name rel and
// what is beneath it, would not keep what rel holds in root from the
// terminal: a symlink at rel or on the way to it leads to another name,
// and a file with a second name can be read under that one. With symlinks
// false a symlink is no error: a scoped session's exports follow none.
func hideable(root *os.Root, rel string, symlinks bool) error {
	dir := ""
	for part := range strings.SplitSeq(path.Dir(rel), "/") {
		dir = path.Join(dir, part)
		info, err := root.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode().IsRegular() {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			if !symlinks {
				return nil
			}
			return fmt.Errorf("~/%s is not a plain directory", dir)
		}
	}
	info, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if !symlinks {
			return nil
		}
		return fmt.Errorf("~/%s is a symlink", rel)
	}
	if !info.IsDir() {
		return oneName(rel, info)
	}
	entries := 0
	return fs.WalkDir(root.FS(), rel, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entries++; entries > maxHiddenEntries {
			return fmt.Errorf("~/%s holds more than %d files", rel, maxHiddenEntries)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		entry, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		return oneName(p, entry)
	})
}

func oneName(rel string, info fs.FileInfo) error {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && info.Mode().IsRegular() && st.Nlink > 1 {
		return fmt.Errorf("~/%s has another name", rel)
	}
	return nil
}

// terminalHidden are the paths of the member home at homePath that a scoped
// environment terminal never sees: every login in logins (agentLogins),
// every shipped agent's account file, terminalCredentials, and what
// gitConfigHidden lists. home is the home's path in the terminal. It is an
// error, and the terminal does not open, when a path cannot be hidden
// (hideable) or a git configuration file cannot be read.
func terminalHidden(homePath, home string, logins map[string][]string) ([]string, error) {
	root, err := os.OpenRoot(homePath)
	if err != nil {
		return nil, fmt.Errorf("scheduler: open the member home: %w", err)
	}
	defer func() { _ = root.Close() }()
	hidden := slices.Clone(terminalCredentials)
	for _, rels := range logins {
		hidden = append(hidden, rels...)
	}
	for _, profile := range harness.Profiles() {
		hidden = append(hidden, accountFiles(profile)...)
	}
	configs, err := gitConfigHidden(root, home)
	if err != nil {
		return nil, fmt.Errorf("scheduler: %w cannot open a terminal: %w", ErrScopedSessions, err)
	}
	hidden = append(hidden, configs...)
	slices.Sort(hidden)
	hidden = slices.Compact(hidden)
	for _, rel := range hidden {
		if err = hideable(root, rel, true); err != nil {
			return nil, fmt.Errorf("scheduler: %w cannot open a terminal that hides ~/%s: %w", ErrScopedSessions, rel, err)
		}
	}
	return hidden, nil
}

// reaches reports whether a session with the scope is exported rel, a
// part of it, or a directory that holds it.
func (h homeScope) reaches(rel string) bool {
	if slices.ContainsFunc(h.denied, func(d string) bool { return rel == d || beneath(rel, d) }) {
		return false
	}
	return slices.ContainsFunc(slices.Concat(h.write, h.read), func(p string) bool { return rel == p || beneath(rel, p) || beneath(p, rel) })
}

// sessionScopes is the scope of a session of each agent in logins that
// member can run with one, by agent name.
func (s *Scheduler) sessionScopes(ctx context.Context, member domain.MemberID, logins map[string][]string) map[string]homeScope {
	scopes := map[string]homeScope{}
	for agent := range logins {
		profile, _, err := s.launchProfile(ctx, member, member, agent)
		if err != nil {
			continue
		}
		if scope, scopeErr := scopeFor(profile, false, false, false, logins); scopeErr == nil {
			scopes[agent] = scope
		}
	}
	return scopes
}

// loginInReachLocked refuses a definition of the agent name that keeps
// its login at rels while a session or sign-in of another agent is open on
// member's home and reaches one of them, or has no scope in scopes to
// tell: its mounts were planned before rels held a login, and stay as
// planned while it lives. One that is still starting counts, whatever it
// has planned so far. s.mu is held.
func (s *Scheduler) loginInReachLocked(member domain.MemberID, name string, rels []string, scopes map[string]homeScope) error {
	open := map[string]bool{}
	for _, e := range s.runs {
		if e.memberID == member {
			open[e.harness] = true
		}
	}
	for _, sign := range s.loginSignIns {
		if sign.member == member {
			open[sign.agent] = true
		}
	}
	delete(open, name)
	for _, agent := range slices.Sorted(maps.Keys(open)) {
		scope, known := scopes[agent]
		for _, rel := range rels {
			if !known || scope.reaches(rel) {
				return fmt.Errorf("scheduler: %w cannot define %s while a session or sign-in of %s is open, which was started able to read ~/%s, where %s would keep its login; end it or keep the login elsewhere, then define %s again", ErrScopedSessions, name, agent, rel, name, name)
			}
		}
	}
	return nil
}

// DefineAgent runs store, which saves member's definition of the agent
// name that keeps its login at credentialPaths. With scoped sessions, a
// definition that changes the login paths a terminal hides first stops
// member's terminal, which was made without them, and no terminal opens
// until store returns: the next open makes one that hides them. A
// terminal that cannot be stopped refuses the definition, and so does an
// open session or sign-in that reaches the login (loginInReachLocked):
// none starts between that check and store.
func (s *Scheduler) DefineAgent(ctx context.Context, member domain.MemberID, name string, credentialPaths []string, store func() error) error {
	if !s.cfg.ScopedSessions {
		return store()
	}
	lock := s.terminalLock(member)
	lock.Lock()
	defer lock.Unlock()
	logins, err := s.agentLogins(ctx, member)
	if err != nil {
		return err
	}
	scopes, before := s.sessionScopes(ctx, member, logins), scopedTerminalPrefix(logins)
	if logins[name], err = (harness.Profile{Name: name, CredentialPaths: credentialPaths}).LoginPaths(); err != nil {
		return fmt.Errorf("scheduler: %w", err)
	}
	// Refused before the terminal is stopped for nothing.
	s.mu.Lock()
	err = s.loginInReachLocked(member, name, logins[name], scopes)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if scopedTerminalPrefix(logins) != before {
		if err = s.stopTerminalLocked(ctx, member); err != nil {
			return fmt.Errorf("scheduler: %w cannot define %s while your environment terminal, which would show its login, cannot be stopped: %w", ErrScopedSessions, name, err)
		}
		s.touchTerminalCache(member)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.loginInReachLocked(member, name, logins[name], scopes); err != nil {
		return err
	}
	return store()
}
