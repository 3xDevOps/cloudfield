package draft

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

type programFixture struct {
	fixture
	publications map[int64]Publication
	root         string
}

func (f *programFixture) Program(_ context.Context, _ *sql.Tx, r Request, p Result) (Publication, string, error) {
	pub := f.publications[p.Generation]
	if pub.Session == "" {
		pub.Session = r.Session
	}
	return pub, filepath.Join(f.root, p.Digest), nil
}

func TestProgramLaunch(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, "draft.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f := &programFixture{root: root, publications: map[int64]Publication{}}
	s, err := New(ctx, db, f)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Owner: Owner{"cluster", "team", "member"}, Draft: "draft", Session: "first", Operation: "one", Action: "pin", Scope: "launch", Version: 1, Expected: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1, ArgumentDigest: strings.Repeat("c", 64), Expires: time.Now().Add(time.Hour).Unix()}
	publish := func(g int64, data string) {
		t.Helper()
		digest := fmt.Sprintf("%064x", g)
		f.publications[g] = Publication{Cluster: r.Cluster, Draft: r.Draft, Digest: digest, Version: 1, Total: 100, Disk: vmimage.ProgramVersion{Version: 1, Generation: uint64(g), Team: r.Team, Member: r.Member, Size: int64(len(data)), Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}}
		if err := os.WriteFile(filepath.Join(root, digest), []byte(data), 0400); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT OR REPLACE INTO drafts(cluster,team,member,draft,generation,editor,published,total,digest) VALUES(?,?,?,?,?,'',?,100,?)`, r.Cluster, r.Team, r.Member, r.Draft, g, g, digest); err != nil {
			t.Fatal(err)
		}
	}
	publish(1, "one")
	dir := filepath.Join(root, "first")
	results := make(chan Request, 2)
	for _, op := range []string{"one", "other"} {
		q := r
		q.Operation = op
		go func() {
			p, _, err := s.PinProgram(ctx, q, dir)
			if err != nil || p.Status != "pinned" {
				q.Operation = ""
			}
			results <- q
		}()
	}
	a, b := <-results, <-results
	if (a.Operation == "") == (b.Operation == "") {
		t.Fatal(a, b)
	}
	if a.Operation == "" {
		a = b
	}
	publish(2, "two")
	check := func(q Request, want string, replayed bool) {
		t.Helper()
		p, d, err := s.PinProgram(ctx, q, filepath.Join(root, q.Session))
		if err != nil || p.Status != "pinned" || p.Replayed != replayed {
			t.Fatal(p, err)
		}
		data, err := os.ReadFile(d.Path)
		if err != nil || string(data) != want {
			t.Fatal(string(data), err)
		}
	}
	check(a, "one", true)
	q := r
	q.Session, q.Operation, q.Expected = "second", "two", 2
	next := filepath.Join(root, q.Session)
	reject := func() {
		t.Helper()
		if _, d, err := s.PinProgram(ctx, q, next); err == nil || d.Path != "" {
			t.Fatal(d, err)
		}
	}
	good := f.publications[2]
	for i := range 10 {
		bad := good
		switch i {
		case 0:
			bad.Cluster = "other"
		case 1:
			bad.Draft = "other"
		case 2:
			bad.Digest = good.Disk.Digest
		case 3:
			bad.Disk.Member = "other"
		case 4:
			bad.Disk.Team = "other"
		case 5:
			bad.Disk.Generation = 1
		case 7:
			bad.Total++
		case 8:
			bad.Session = "other"
		case 9:
			bad.Version++
		case 6:
			bad.Disk.Version = 2
		}
		f.publications[2] = bad
		reject()
	}
	f.publications[2] = good
	path := filepath.Join(root, good.Digest)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.WriteFile(path, []byte("one"), 0400); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("two"), 0400); err != nil {
		t.Fatal(err)
	}
	check(q, "two", true)
	check(a, "one", true)
	f.revoked = true
	reject()
	f.revoked = false
	if _, err := db.Exec("UPDATE drafts SET generation=3"); err != nil {
		t.Fatal(err)
	}
	q.Session, q.Operation, q.Expected = "third", "three", 3
	p, d, err := s.PinProgram(ctx, q, filepath.Join(root, q.Session))
	if err != nil || p.Failure != "selection-required" || d.Path != "" {
		t.Fatal(p, d, err)
	}
}
