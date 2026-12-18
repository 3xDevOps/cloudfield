package gitengine

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// doneWithin fails t unless run returns before limit.
func doneWithin(t *testing.T, limit time.Duration, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("not done within %s", limit)
	}
}

// The reset's lists of a work tree of 300,000 changes take time in
// proportion to the changes.
func TestTheResetListsScaleWithTheChanges(t *testing.T) {
	const n = 300_000
	var settings, added, deleted []string
	links := map[string]string{}
	for i := range n {
		p := "p" + strconv.Itoa(i)
		settings = append(settings, p+"/.claude/skills/s.md")
		added = append(added, p+"/.claude/skills/s.md", "n"+strconv.Itoa(i)+"/f")
		deleted = append(deleted, "d"+strconv.Itoa(i))
		if i%4 == 0 {
			links["l"+strconv.Itoa(i)+"/.claude/settings.json"] = "../x" + strconv.Itoa(i)
		}
	}
	slices.Sort(settings)
	slices.Sort(added)
	tree := &baseTree{format: "sha1", files: map[string]baseFile{}, dirs: map[string]bool{}}

	var moves []moved
	var others, linked []string
	doneWithin(t, 60*time.Second, func() {
		linked = linksToChanged(links, slices.Concat(added, deleted))
		moves = settingsMoves(settings, linked)
		others = otherChanges(treeChanges{added: added, deleted: deleted}, moves, tree)
	})
	if len(linked) != 0 || len(moves) != n || len(others) != 2*n {
		t.Errorf("%d links, %d moves and %d other changes, want 0, %d and %d", len(linked), len(moves), len(others), n, 2*n)
	}
}

// A base commit of 200,000 distinct folders at one level is read in time
// in proportion to its trees.
func TestReadingTheBaseScalesWithItsTrees(t *testing.T) {
	const n = 200_000
	objects := map[string]gitObject{}
	put := func(kind, data string) string {
		id := objectID("sha1", kind, data)
		objects[id] = gitObject{kind, data}
		return id
	}
	raw := func(id string) string {
		b := make([]byte, 20)
		for i := range b {
			v, _ := strconv.ParseUint(id[2*i:2*i+2], 16, 8)
			b[i] = byte(v)
		}
		return string(b)
	}
	var root strings.Builder
	var names []string
	for i := range n {
		names = append(names, "d"+strconv.Itoa(i))
	}
	slices.Sort(names)
	for _, name := range names {
		sub := put("tree", "100644 f\x00"+raw(put("blob", name)))
		root.WriteString("40000 " + name + "\x00" + raw(sub))
	}
	base := put("commit", "tree "+put("tree", root.String())+"\n")
	var git ResetGit = func(_ bool, input []byte, args ...string) (string, error) {
		var out strings.Builder
		for id := range strings.SplitSeq(strings.TrimSpace(string(input)), "\n") {
			obj := objects[id]
			out.WriteString(id + " " + obj.kind + " " + strconv.Itoa(len(obj.data)) + "\n")
			if !slices.Contains(args, "--batch-check") {
				out.WriteString(obj.data + "\n")
			}
		}
		return out.String(), nil
	}

	var tree *baseTree
	var err error
	doneWithin(t, 60*time.Second, func() { tree, err = readBaseTree(base, git) })
	if err != nil || len(tree.files) != n {
		t.Fatalf("read %v files, %v; want %d", tree, err, n)
	}
}
