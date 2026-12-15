// Package credscan finds forge credentials in a tree of files read without
// following a symlink: git configuration files that hold one, and paths
// that cannot be read for one.
package credscan

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/secretscan"
)

// Unreadable is a path that cannot be shown to hold no credential: a
// symlink, a non-directory or a second name stands in its way, or it is a
// git configuration include that is not read.
type Unreadable struct {
	Path string
	Why  string
}

func (e *Unreadable) Error() string { return fmt.Sprintf("%s: %s", e.Path, e.Why) }

// Tree is a tree of files read without following a symlink: an *os.Root,
// or the Layers of an overlay.
type Tree interface {
	Lstat(name string) (fs.FileInfo, error)
	Open(name string) (*os.File, error)
}

// Layers is the tree an overlay shows: a path in Upper, else the one in
// Lower. A whiteout in Upper, or a non-directory in Upper on the way to the
// path, leaves the path absent. A path in Lowered, and anything under it,
// is read in Lower.
type Layers struct {
	Upper, Lower *os.Root
	Lowered      []string
}

func (l Layers) layer(name string) (*os.Root, error) {
	clean := path.Clean(name)
	for _, low := range l.Lowered {
		if clean == low || strings.HasPrefix(clean, low+"/") {
			return l.Lower, nil
		}
	}
	info, err := l.Upper.Lstat(name)
	switch {
	case err == nil && info.Mode()&fs.ModeCharDevice != 0, errors.Is(err, syscall.ENOTDIR):
		return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrNotExist}
	case err == nil:
		return l.Upper, nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	return l.Lower, nil
}

func (l Layers) Lstat(name string) (fs.FileInfo, error) {
	root, err := l.layer(name)
	if err != nil {
		return nil, err
	}
	return root.Lstat(name)
}

func (l Layers) Open(name string) (*os.File, error) {
	root, err := l.layer(name)
	if err != nil {
		return nil, err
	}
	return root.Open(name)
}

// MaxGitConfigs bounds the git configuration files, includes among them,
// one scan reads.
const MaxGitConfigs = 32

// MaxGitConfigSize is the largest git configuration file a scan reads; a
// larger one is Unreadable.
const MaxGitConfigSize = 4 << 20

// GitConfigs lists, of the git configuration files start in root and the
// files in root they include, the ones that hold a credential: a
// credential helper other than one of git's own, an HTTP extra header, a
// URL with a password, or anything the secret scanner finds; and the
// credential stores git's own helpers are told to keep, with --file or
// --socket, in root. Each file is
// read whole. tildeIsRoot is true when root is the home an include's "~/"
// names. An include outside root, past MaxGitConfigs, or larger than
// MaxGitConfigSize, and a configuration path PlainPath refuses, is an
// *Unreadable error.
func GitConfigs(root Tree, start []string, tildeIsRoot bool) ([]string, error) {
	found, _, err := scanGitConfigs(root, start, tildeIsRoot)
	return found, err
}

// CheckoutConfig is GitConfigs of a checkout's .git/config in root, and
// whether those files also send a push or fetch elsewhere than the
// remote's URL: a remote's push URL, or a URL rewrite.
func CheckoutConfig(root Tree) (found []string, redirects bool, err error) {
	return scanGitConfigs(root, []string{".git/config"}, false)
}

func scanGitConfigs(root Tree, start []string, tildeIsRoot bool) (found []string, redirects bool, err error) {
	seen := map[string]bool{}
	queue := slices.Clone(start)
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		if seen[rel] {
			continue
		}
		if len(seen) == MaxGitConfigs {
			return nil, false, &Unreadable{Path: rel, Why: "it is one git configuration include too many to read"}
		}
		seen[rel] = true
		if err = PlainPath(root, rel); err != nil {
			return nil, false, err
		}
		file, scanErr := scanGitConfig(root, rel, tildeIsRoot, !slices.Contains(start, rel))
		if scanErr != nil {
			return nil, false, scanErr
		}
		if file.secret {
			found = append(found, rel)
		}
		for _, store := range file.stores {
			if err = PlainPath(root, store); err != nil {
				return nil, false, err
			}
			if !slices.Contains(found, store) {
				found = append(found, store)
			}
		}
		redirects = redirects || file.redirects
		queue = append(queue, file.includes...)
	}
	return found, redirects, nil
}

type gitConfigFile struct {
	includes, stores  []string
	secret, redirects bool
}

// ReadWhole reads rel in root, up to MaxGitConfigSize; a larger file is
// Unreadable, and a missing one an fs.ErrNotExist error.
func ReadWhole(root Tree, rel string) ([]byte, error) {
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

func scanGitConfig(root Tree, rel string, tildeIsRoot, included bool) (gitConfigFile, error) {
	data, err := ReadWhole(root, rel)
	if errors.Is(err, fs.ErrNotExist) {
		if included {
			return gitConfigFile{}, &Unreadable{Path: rel, Why: "it is included and not there"}
		}
		return gitConfigFile{}, nil
	}
	if err != nil {
		return gitConfigFile{}, err
	}
	var file gitConfigFile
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
			store, own, ok := helperStore(value, tildeIsRoot)
			switch {
			case !ok:
				return gitConfigFile{}, &Unreadable{Path: rel, Why: "it names a credential store that cannot be found"}
			case !own:
				file.secret = true
			case store != "":
				file.stores = append(file.stores, store)
			}
		case key == "extraheader":
			file.secret = true
		case key == "pushurl" && strings.HasPrefix(section, "remote"),
			(key == "insteadof" || key == "pushinsteadof") && strings.HasPrefix(section, "url"):
			file.redirects = true
		case key == "path" && strings.HasPrefix(section, "include"):
			if !parsed {
				return gitConfigFile{}, &Unreadable{Path: rel, Why: "it has an include path that cannot be read"}
			}
			inc, ok := includedPath(rel, value, tildeIsRoot)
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
// git's own helpers, and store is then the file or socket it names with
// --file or --socket, or "" for its default. ok is false for one of git's
// own helpers given arguments whose path cannot be found in the tree: a
// path not written "~/" with tildeIsRoot, one with characters a shell
// would expand, or an argument other than cache's --timeout.
func helperStore(value string, tildeIsRoot bool) (store string, own, ok bool) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return "", true, true
	}
	if !slices.Contains(gitHelpers, fields[0]) {
		return "", false, true
	}
	flag := map[string]string{"store": "--file", "cache": "--socket"}[fields[0]]
	if flag == "" || len(fields) == 1 {
		return "", true, true
	}
	var args []string
	for _, f := range fields[1:] {
		if name, v, cut := strings.Cut(f, "="); cut && strings.HasPrefix(name, "--") {
			args = append(args, name, v)
		} else {
			args = append(args, f)
		}
	}
	named := ""
	for i := 0; i < len(args); i += 2 {
		switch {
		case i+1 == len(args):
			return "", true, false
		case args[i] == flag:
			named = args[i+1]
		case args[i] != "--timeout" || fields[0] != "cache":
			return "", true, false
		}
	}
	if named == "" {
		return "", true, true
	}
	p, home := strings.CutPrefix(named, "~/")
	if !home || !tildeIsRoot || strings.Trim(p, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/-") != "" {
		return "", true, false
	}
	p = path.Clean(p)
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", true, false
	}
	return p, true, true
}

// gitHelpers are the credential helpers that keep no credential in the
// configuration itself; an empty one resets the list.
var gitHelpers = []string{"", "store", "cache", "osxkeychain", "libsecret", "manager", "manager-core"}

var userinfoPassword = regexp.MustCompile(`://[^/@\s]*:[^/@\s]*@`)

// includedPath resolves an include.path value of the configuration at rel
// to a path beneath the root; ok is false for one outside it.
func includedPath(rel, value string, tildeIsRoot bool) (string, bool) {
	var p string
	switch {
	case strings.HasPrefix(value, "~/") && tildeIsRoot:
		p = strings.TrimPrefix(value, "~/")
	case path.IsAbs(value) || strings.HasPrefix(value, "~"):
		return "", false
	default:
		p = path.Join(path.Dir(rel), value)
	}
	p = path.Clean(p)
	return p, p != "." && !strings.HasPrefix(p, "../") && p != ".."
}

// PlainPath is an *Unreadable error when a directory on the way to rel is
// not a plain directory, or rel is there and is not a plain file with one
// name or a socket.
func PlainPath(root Tree, rel string) error {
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
	if OtherNames(info) {
		return &Unreadable{Path: rel, Why: "it has another name in the tree"}
	}
	return nil
}
