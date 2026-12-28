// Package credscan finds forge credentials in a checkout's git
// configuration, read without following a symlink.
package credscan

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/secretscan"
)

// Unreadable is a path that cannot be shown to hold no credential: a
// symlink, a non-directory or a second name stands in its way, or it is a
// git configuration include that is not read.
type Unreadable struct {
	Path string
	Why  string
}

func (e *Unreadable) Error() string { return fmt.Sprintf("%s: %s", e.Path, e.Why) }

// MaxGitConfigs bounds the git configuration files that are there,
// includes among them, one scan reads.
const MaxGitConfigs = 32

// MaxGitConfigSize is the largest git configuration file a scan reads; a
// larger one is Unreadable.
const MaxGitConfigSize = 4 << 20

// redirectKeys are the keys, by section, that send a push or fetch
// elsewhere than a remote's URL: a remote's push URL and the URL rewrites.
var redirectKeys = map[string][]string{"remote": {"pushurl"}, "url": {"insteadof", "pushinsteadof"}}

// RedirectKeys matches the full names of redirectKeys, as git config
// --name-only --get-regexp prints them.
var RedirectKeys = func() string {
	var alts []string
	for _, section := range slices.Sorted(maps.Keys(redirectKeys)) {
		alts = append(alts, section+`\..+\.(`+strings.Join(redirectKeys[section], "|")+`)`)
	}
	return "^(" + strings.Join(alts, "|") + ")$"
}()

// maxModuleDirs bounds the directories under .git/modules one scan visits.
const maxModuleDirs = 1024

// CheckoutConfig lists, of the git configuration files of a checkout in
// root, the ones that hold a credential: a credential helper other than one
// of git's own, an HTTP extra header, a URL with a password, or anything
// the secret scanner finds; and in redirected the ones holding a
// redirectKeys key. The files are .git/config, .git/config.worktree, the
// config and config.worktree of each submodule's git directory under
// .git/modules, and every file they include, with or without a condition.
// Each file is read whole. An include outside root, past MaxGitConfigs, or
// larger than MaxGitConfigSize, one of git's own helpers told to keep
// credentials in a file or socket, a configuration path plainPath refuses,
// and a .git/modules past maxModuleDirs or holding a symlink, is an
// *Unreadable error.
func CheckoutConfig(root *os.Root) (found, redirected []string, err error) {
	start, err := moduleConfigs(root)
	if err != nil {
		return nil, nil, err
	}
	start = append([]string{".git/config", ".git/config.worktree"}, start...)
	seen := map[string]bool{}
	read := 0
	queue := slices.Clone(start)
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if err = plainPath(root, rel); err != nil {
			return nil, nil, err
		}
		file, scanErr := scanGitConfig(root, rel, !slices.Contains(start, rel))
		if scanErr != nil {
			return nil, nil, scanErr
		}
		if !file.present {
			continue
		}
		if read++; read > MaxGitConfigs {
			return nil, nil, &Unreadable{Path: rel, Why: "it is one git configuration include too many to read"}
		}
		if file.secret {
			found = append(found, rel)
		}
		if file.redirects {
			redirected = append(redirected, rel)
		}
		queue = append(queue, file.includes...)
	}
	return found, redirected, nil
}

// moduleConfigs lists the config and config.worktree of each git directory
// under .git/modules: a directory holding HEAD, whose modules directory
// holds those of its own submodules. A module's name may hold slashes, so
// any other directory is walked on.
func moduleConfigs(root *os.Root) ([]string, error) {
	var out []string
	queue := []string{".git/modules"}
	for visited := 0; len(queue) > 0; visited++ {
		dir := queue[0]
		queue = queue[1:]
		if visited == maxModuleDirs {
			return nil, &Unreadable{Path: dir, Why: "it is one submodule directory too many to read"}
		}
		if err := plainPath(root, dir+"/HEAD"); err != nil {
			return nil, err
		}
		if _, err := root.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		if _, err := root.Lstat(dir + "/HEAD"); err == nil {
			out = append(out, dir+"/config", dir+"/config.worktree")
			queue = append(queue, dir+"/modules")
			continue
		}
		f, err := root.Open(dir)
		if err != nil {
			return nil, err
		}
		entries, err := f.ReadDir(maxModuleDirs + 1)
		_ = f.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		for _, e := range entries {
			switch {
			case e.Type()&fs.ModeSymlink != 0:
				return nil, &Unreadable{Path: dir + "/" + e.Name(), Why: "it is a symlink"}
			case e.IsDir():
				queue = append(queue, dir+"/"+e.Name())
			}
		}
	}
	return out, nil
}

type gitConfigFile struct {
	includes []string
	// present is false for an optional file that is not there.
	present           bool
	secret, redirects bool
}

// readWhole reads rel in root, up to MaxGitConfigSize; a larger file is
// Unreadable, and a missing one an fs.ErrNotExist error.
func readWhole(root *os.Root, rel string) ([]byte, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxGitConfigSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxGitConfigSize {
		return nil, &Unreadable{Path: rel, Why: "it is too large to read whole"}
	}
	return data, nil
}

func scanGitConfig(root *os.Root, rel string, included bool) (gitConfigFile, error) {
	data, err := readWhole(root, rel)
	if errors.Is(err, fs.ErrNotExist) {
		if included {
			return gitConfigFile{}, &Unreadable{Path: rel, Why: "it is included and not there"}
		}
		return gitConfigFile{}, nil
	}
	if err != nil {
		return gitConfigFile{}, err
	}
	file := gitConfigFile{present: true}
	section := ""
	lines := bufio.NewScanner(strings.NewReader(string(data)))
	lines.Buffer(nil, MaxGitConfigSize+1)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if userinfoPassword.MatchString(line) {
			file.secret = true
		}
		if header, rest, ok := strings.Cut(line, "]"); ok && strings.HasPrefix(line, "[") {
			section, line = strings.ToLower(strings.TrimPrefix(header, "[")), strings.TrimSpace(rest)
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value, parsed := gitValue(value)
		switch {
		case key == "helper" && !parsed:
			file.secret = true
		case key == "helper":
			own, ok := helperStore(value)
			switch {
			case !ok:
				return gitConfigFile{}, &Unreadable{Path: rel, Why: "it names a credential store that cannot be found"}
			case !own:
				file.secret = true
			}
		case key == "extraheader":
			file.secret = true
		case slices.Contains(redirectKeys[sectionName(section)], key):
			file.redirects = true
		case key == "path" && strings.HasPrefix(section, "include"):
			if !parsed {
				return gitConfigFile{}, &Unreadable{Path: rel, Why: "it has an include path that cannot be read"}
			}
			inc, ok := includedPath(rel, value)
			if !ok {
				return gitConfigFile{}, &Unreadable{Path: rel, Why: fmt.Sprintf("it includes %s, outside the tree", value)}
			}
			file.includes = append(file.includes, inc)
		}
	}
	if err := lines.Err(); err != nil {
		return gitConfigFile{}, err
	}
	file.secret = file.secret || len(secretscan.Scan(rel, data)) > 0
	return file, nil
}

// sectionName is the name of section, a header as scanGitConfig lowercases
// it, without its subsection: "remote" of `remote "origin"` and of the
// older remote.origin.
func sectionName(section string) string {
	name, _, _ := strings.Cut(section, " ")
	name, _, _ = strings.Cut(name, ".")
	return strings.TrimSpace(name)
}

// gitValue reads a configuration value as git does: blanks outside quotes
// are one space each and dropped at either end, double quotes are removed,
// a backslash escape is applied, and a # or ; outside quotes starts a
// comment. ok is false for a value git refuses or one that goes on to the
// next line.
func gitValue(raw string) (value string, ok bool) {
	var b strings.Builder
	quoted, spaces := false, 0
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !quoted && (c == ' ' || c == '\t') {
			if b.Len() > 0 {
				spaces++
			}
			continue
		}
		if !quoted && (c == '#' || c == ';') {
			break
		}
		b.WriteString(strings.Repeat(" ", spaces))
		spaces = 0
		switch c {
		case '\\':
			i++
			if i == len(raw) {
				return "", false
			}
			switch raw[i] {
			case '\\', '"':
				b.WriteByte(raw[i])
			case 't':
				b.WriteByte('\t')
			case 'n':
				b.WriteByte('\n')
			case 'b':
				b.WriteByte('\b')
			default:
				return "", false
			}
		case '"':
			quoted = !quoted
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), !quoted
}

// helperStore reads a credential.helper value. own is true for one of
// git's own helpers. ok is false for one of git's own helpers told where to
// keep credentials, with --file or --socket, or given an argument other
// than cache's --timeout.
func helperStore(value string) (own, ok bool) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return true, true
	}
	if !slices.Contains(gitHelpers, fields[0]) {
		return false, true
	}
	flag := map[string]string{"store": "--file", "cache": "--socket"}[fields[0]]
	if flag == "" || len(fields) == 1 {
		return true, true
	}
	var args []string
	for _, f := range fields[1:] {
		if name, v, cut := strings.Cut(f, "="); cut && strings.HasPrefix(name, "--") {
			args = append(args, name, v)
		} else {
			args = append(args, f)
		}
	}
	for i := 0; i < len(args); i += 2 {
		if i+1 == len(args) || args[i] != "--timeout" || fields[0] != "cache" {
			return true, false
		}
	}
	return true, true
}

// gitHelpers are the credential helpers that keep no credential in the
// configuration itself; an empty one resets the list.
var gitHelpers = []string{"", "store", "cache", "osxkeychain", "libsecret", "manager", "manager-core"}

var userinfoPassword = regexp.MustCompile(`://[^/@\s]*:[^/@\s]*@`)

// includedPath resolves an include.path value of the configuration at rel
// to a path beneath the root; ok is false for one outside it.
func includedPath(rel, value string) (string, bool) {
	if path.IsAbs(value) || strings.HasPrefix(value, "~") {
		return "", false
	}
	p := path.Clean(path.Join(path.Dir(rel), value))
	return p, p != "." && !strings.HasPrefix(p, "../") && p != ".."
}

// plainPath is an *Unreadable error when a directory on the way to rel is
// not a plain directory, or rel is there and is not a plain file with one
// name or a socket.
func plainPath(root *os.Root, rel string) error {
	dir := ""
	parts := strings.Split(rel, "/")
	for _, part := range parts[:len(parts)-1] {
		dir = path.Join(dir, part)
		info, err := root.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return &Unreadable{Path: rel, Why: fmt.Sprintf("%s is not a plain directory", dir)}
		}
	}
	info, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() && info.Mode()&fs.ModeSocket == 0 {
		return &Unreadable{Path: rel, Why: "it is not a plain file"}
	}
	if otherNames(info) {
		return &Unreadable{Path: rel, Why: "it has another name in the tree"}
	}
	return nil
}
