package gitengine

import (
	"context"
	"crypto/sha1" //nolint:gosec // git names sha1 objects by their SHA-1.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
)

// maxBaseBytes bounds the bytes of the commit and trees a reset reads to
// take a base commit's tree.
var maxBaseBytes = 256 << 20

// maxHashBytes bounds the size of a work tree file a reset hashes to
// compare with its base commit; a larger one counts as changed.
var maxHashBytes int64 = 1 << 30

// errBaseUnread wraps every reason a reset cannot take the base commit's
// tree from the checkout.
var errBaseUnread = errors.New("the base commit could not be read whole from the checkout")

// baseTree is the tree of a base commit as a reset takes it: each file,
// symlink and gitlink by path with its mode and id, and each folder.
type baseTree struct {
	format string
	files  map[string]baseFile
	dirs   map[string]bool
}

type baseFile struct{ mode, id string }

// readBaseTree reads the tree of base, the commit id the server holds,
// from the checkout's objects through git cat-file, as data: each object
// counts only when it hashes to the id it was read for, from base down
// through every tree, so neither the index nor a forged object, commit
// graph or replace ref decides what base holds. It reads at most
// maxResetEntries tree entries and maxBaseBytes of objects. Every error
// wraps errBaseUnread.
func readBaseTree(base string, git ResetGit) (*baseTree, error) {
	if !validObjectID(base) {
		return nil, fmt.Errorf("%w: %q is not a commit id", errBaseUnread, base)
	}
	t := &baseTree{format: "sha1", files: map[string]baseFile{}, dirs: map[string]bool{}}
	if len(base) == 64 {
		t.format = "sha256"
	}
	budget := maxBaseBytes
	got, err := readObjects([]string{base}, t.format, git, &budget)
	if err != nil {
		return nil, err
	}
	commit := got[base]
	tree, ok := strings.CutPrefix(commit.data, "tree ")
	if commit.kind != "commit" || !ok || len(tree) <= len(base) || tree[len(base)] != '\n' || !validObjectID(tree[:len(base)]) {
		return nil, fmt.Errorf("%w: %s is not a commit naming a tree", errBaseUnread, base)
	}
	type pending struct{ dir, id string }
	level := []pending{{".", tree[:len(base)]}}
	entries := 0
	for len(level) > 0 {
		var ids []string
		listed := map[string]bool{}
		for _, p := range level {
			if !listed[p.id] {
				listed[p.id] = true
				ids = append(ids, p.id)
			}
		}
		if got, err = readObjects(ids, t.format, git, &budget); err != nil {
			return nil, err
		}
		var next []pending
		for _, p := range level {
			obj := got[p.id]
			if obj.kind != "tree" {
				return nil, fmt.Errorf("%w: %s is not a tree", errBaseUnread, p.id)
			}
			for data := obj.data; data != ""; {
				mode, rest, _ := strings.Cut(data, " ")
				name, rest, _ := strings.Cut(rest, "\x00")
				if entries++; entries > maxResetEntries || len(rest) < len(base)/2 || name == "" || name == "." || name == ".." || name == ".git" || strings.Contains(name, "/") {
					return nil, fmt.Errorf("%w: tree %s does not read as a tree of at most %d entries", errBaseUnread, p.id, maxResetEntries)
				}
				id := hex.EncodeToString([]byte(rest[:len(base)/2]))
				data = rest[len(base)/2:]
				rel := path.Join(p.dir, name)
				switch canonMode, modeOK := treeMode(mode); {
				case !modeOK:
					return nil, fmt.Errorf("%w: tree %s holds %s with mode %q", errBaseUnread, p.id, noteName(rel), mode)
				case canonMode == "40000":
					t.dirs[rel] = true
					next = append(next, pending{rel, id})
				default:
					t.files[rel] = baseFile{canonMode, id}
				}
			}
		}
		level = next
	}
	return t, nil
}

// treeMode is the mode git takes a tree entry's mode for: octal digits,
// read as a folder, a symlink, a file, executable when its owner may run
// it, or else a gitlink.
func treeMode(mode string) (string, bool) {
	m, err := strconv.ParseUint(mode, 8, 32)
	if err != nil {
		return "", false
	}
	switch m & 0o170000 {
	case 0o040000:
		return "40000", true
	case 0o120000:
		return "120000", true
	case 0o100000:
		if m&0o100 != 0 {
			return "100755", true
		}
		return "100644", true
	}
	return "160000", true
}

type gitObject struct{ kind, data string }

// readObjects reads ids with one git cat-file --batch, once git cat-file
// --batch-check gives sizes that add up to no more than budget, takes them
// from budget, and keeps each object only when it has the size checked
// and its type, size and content hash to its id.
func readObjects(ids []string, format string, git ResetGit, budget *int) (map[string]gitObject, error) {
	input := []byte(strings.Join(ids, "\n") + "\n")
	out, err := git(true, input, "--no-replace-objects", "cat-file", "--batch-check")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errBaseUnread, err)
	}
	sizes := make(map[string]int, len(ids))
	for _, id := range ids {
		var line string
		line, out, _ = strings.Cut(out, "\n")
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] != id {
			return nil, fmt.Errorf("%w: object %s is not in the checkout", errBaseUnread, id)
		}
		size, sizeErr := strconv.Atoi(fields[2])
		if *budget -= size; sizeErr != nil || size < 0 || *budget < 0 {
			return nil, fmt.Errorf("%w: its commit and trees hold more than %d bytes", errBaseUnread, maxBaseBytes)
		}
		sizes[id] = size
	}
	if out, err = git(true, input, "--no-replace-objects", "cat-file", "--batch"); err != nil {
		return nil, fmt.Errorf("%w: %v", errBaseUnread, err)
	}
	got := make(map[string]gitObject, len(ids))
	for _, id := range ids {
		header, rest, _ := strings.Cut(out, "\n")
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[0] != id {
			return nil, fmt.Errorf("%w: object %s is not in the checkout", errBaseUnread, id)
		}
		size, sizeErr := strconv.Atoi(fields[2])
		if sizeErr != nil || size != sizes[id] || len(rest) <= size || rest[size] != '\n' {
			return nil, fmt.Errorf("%w: object %s was not read whole", errBaseUnread, id)
		}
		obj := gitObject{kind: fields[1], data: rest[:size]}
		if objectID(format, obj.kind, obj.data) != id {
			return nil, fmt.Errorf("%w: the object read for %s is not that object", errBaseUnread, id)
		}
		got[id], out = obj, rest[size+1:]
	}
	return got, nil
}

// objectID is the id git gives an object of kind holding data.
func objectID(format, kind, data string) string {
	h := sha256.New()
	if format != "sha256" {
		h = sha1.New() //nolint:gosec // git names sha1 objects by their SHA-1.
	}
	h.Write([]byte(kind + " " + strconv.Itoa(len(data)) + "\x00" + data))
	return hex.EncodeToString(h.Sum(nil))
}

// treeChanges is how a work tree differs from a base tree: the paths of
// files and symlinks base holds and the work tree holds otherwise, those
// it adds and those it lacks, each sorted, and each symlink base holds
// unchanged at a settings path with its target.
type treeChanges struct {
	changed, added, deleted []string
	links                   map[string]string
}

// compareWorkTree walks the work tree, following no symlink and reading
// at most maxResetEntries entries, and compares it with t, hashing each
// file and symlink t holds, with no filter: a folder at a gitlink of t is
// walked, its files counted as added, and any other entry there is not
// compared; an entry that is neither a file, a symlink nor a folder is
// not counted. With no t every file and symlink is added.
func (r *resetRun) compareWorkTree(t *baseTree) (treeChanges, error) {
	c := treeChanges{links: map[string]string{}}
	seen := map[string]bool{}
	queue, count := []string{"."}, 0
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		entries, err := listDir(r.root, dir)
		if count += len(entries); errors.Is(err, errTooManyEntries) || count > maxResetEntries {
			return treeChanges{}, workTreeTooLarge()
		}
		if err != nil {
			return treeChanges{}, fmt.Errorf("compare the work tree with its base commit: %w", err)
		}
		for _, e := range entries {
			rel := path.Join(dir, e.Name())
			var f baseFile
			inBase := false
			if t != nil {
				f, inBase = t.files[rel]
			}
			switch {
			case rel == ".git":
			case inBase && f.mode == "160000":
				seen[rel] = true
				if e.IsDir() {
					queue = append(queue, rel)
				}
			case e.IsDir():
				queue = append(queue, rel)
			case !e.Type().IsRegular() && e.Type()&fs.ModeSymlink == 0:
			case !inBase:
				c.added = append(c.added, rel)
			default:
				seen[rel] = true
				same, target, sameErr := r.sameAsBase(rel, f, t.format)
				if sameErr != nil {
					return treeChanges{}, sameErr
				}
				if !same {
					c.changed = append(c.changed, rel)
				} else if f.mode == "120000" && settingsPath(rel) {
					c.links[rel] = target
				}
			}
		}
	}
	if t != nil {
		for rel := range t.files {
			if !seen[rel] {
				c.deleted = append(c.deleted, rel)
			}
		}
	}
	slices.Sort(c.changed)
	slices.Sort(c.added)
	slices.Sort(c.deleted)
	return c, nil
}

// sameAsBase reports whether rel, a file or symlink of the work tree, has
// f's mode and content, and gives a symlink's target. A file of more than
// maxHashBytes is not hashed and differs.
func (r *resetRun) sameAsBase(rel string, f baseFile, format string) (bool, string, error) {
	info, err := r.root.Lstat(rel)
	if err != nil {
		return false, "", fmt.Errorf("compare %s with its base commit: %w", noteName(rel), err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if f.mode != "120000" {
			return false, "", nil
		}
		target, linkErr := r.root.Readlink(rel)
		if linkErr != nil {
			return false, "", fmt.Errorf("compare %s with its base commit: %w", noteName(rel), linkErr)
		}
		return objectID(format, "blob", target) == f.id, target, nil
	}
	if f.mode == "120000" || !info.Mode().IsRegular() || (f.mode == "100755") != (info.Mode()&0o100 != 0) || info.Size() > maxHashBytes {
		return false, "", nil
	}
	id, err := blobID(context.Background(), r.root, rel, uint64(info.Size()), format)
	if err != nil {
		return false, "", fmt.Errorf("compare %s with its base commit: %w", noteName(rel), err)
	}
	return id == f.id, "", nil
}

// shownAdded is how a path the work tree adds is named: by the first
// folder on its way base does not hold, or itself.
func (t *baseTree) shownAdded(rel string) string {
	for i := range rel {
		if rel[i] == '/' && !t.dirs[rel[:i]] {
			return rel[:i]
		}
	}
	return rel
}
