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
// URL with a password, or anything the secret scanner finds. Each file is
// read whole. tildeIsRoot is true when root is the home an include's "~/"
// names. An include outside root, past MaxGitConfigs, or larger than
// MaxGitConfigSize, and a configuration path PlainPath refuses, is an
// *Unreadable error.
func GitConfigs(root Tree, start []string, tildeIsRoot bool) ([]string, error) {
	var found []string
	seen := map[string]bool{}
	queue := slices.Clone(start)
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		if seen[rel] {
			continue
		}
		if len(seen) == MaxGitConfigs {
			return nil, &Unreadable{Path: rel, Why: "it is one git configuration include too many to read"}
		}
		seen[rel] = true
		if err := PlainPath(root, rel); err != nil {
			return nil, err
		}
		includes, secret, err := scanGitConfig(root, rel, tildeIsRoot)
		if err != nil {
			return nil, err
		}
		if secret {
			found = append(found, rel)
		}
		queue = append(queue, includes...)
	}
	return found, nil
}

func scanGitConfig(root Tree, rel string, tildeIsRoot bool) (includes []string, secret bool, err error) {
	f, err := root.Open(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxGitConfigSize+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > MaxGitConfigSize {
		return nil, false, &Unreadable{Path: rel, Why: "it is too large to read whole"}
	}
	section := ""
	lines := bufio.NewScanner(strings.NewReader(string(data)))
	lines.Buffer(nil, MaxGitConfigSize+1)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if userinfoPassword.MatchString(line) {
			secret = true
		}
		if header, rest, ok := strings.Cut(line, "]"); ok && strings.HasPrefix(line, "[") {
			section, line = strings.ToLower(strings.TrimPrefix(header, "[")), strings.TrimSpace(rest)
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.Trim(strings.TrimSpace(value), `"`)
		switch {
		case key == "helper" && !slices.Contains(gitHelpers, value):
			secret = true
		case key == "extraheader":
			secret = true
		case key == "path" && strings.HasPrefix(section, "include"):
			inc, ok := includedPath(rel, value, tildeIsRoot)
			if !ok {
				return nil, false, &Unreadable{Path: rel, Why: fmt.Sprintf("it includes %s, outside the tree", value)}
			}
			includes = append(includes, inc)
		}
	}
	if err := lines.Err(); err != nil {
		return nil, false, err
	}
	return includes, secret || len(secretscan.Scan(rel, data)) > 0, nil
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
