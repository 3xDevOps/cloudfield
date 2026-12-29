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

func newProgramStore(t *testing.T) (*Store, *programFixture, Request) {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, "draft.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	f := &programFixture{root: root, publications: map[int64]Publication{}}
	s, err := New(ctx, db, f)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Owner: Owner{"cluster", "team", "member"}, Draft: "draft", Session: "first", Operation: "one", Action: "pin", Scope: "launch", Version: 1, Expected: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1, ArgumentDigest: strings.Repeat("c", 64), Expires: time.Now().Add(time.Hour).Unix()}
	return s, f, r
}

func (f *programFixture) prepare(t *testing.T, r Request, g int64, data string) {
	t.Helper()
	digest := fmt.Sprintf("%064x", g)
	snapshot := sealedFixture(r.Owner, 99)
	snapshot.Generation, snapshot.Digest, snapshot.Total = g, digest, 100
	f.publications[g] = Publication{Snapshot: snapshot, Disk: vmimage.ProgramVersion{Version: 1, Generation: uint64(g), Team: r.Team, Member: r.Member, Size: int64(len(data)), Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}}
	if err := os.WriteFile(filepath.Join(f.root, digest), []byte(data), 0400); err != nil {
		t.Fatal(err)
	}
	f.snapshot = snapshot
}

func TestProgramLaunch(t *testing.T) {
	ctx := t.Context()
	s, f, r := newProgramStore(t)
	root, db := f.root, s.db
	publish := func(g int64, data string) {
		t.Helper()
		f.prepare(t, r, g, data)
		digest := f.snapshot.Digest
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
	for i := range 14 {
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
		case 10:
			bad.Generation--
		case 11:
			bad.Verified = false
		case 12:
			bad.Member = "other"
		case 13:
			bad.Complete = false
		case 6:
			bad.Disk.Version = 2
		}
		f.publications[2] = bad
		reject()
	}
	large := good
	large.Files = sealedFixture(r.Owner, limit).Files
	f.publications[2] = large
	if _, d, err := s.PinProgram(ctx, q, next); err != errOversize || d.Path != "" {
		t.Fatal(d, err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM draft_operations WHERE operation=?", q.Operation).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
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
	f.publications[2] = large
	reject()
	f.publications[2] = good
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

	q.Operation, q.PreviousGeneration, q.PreviousDigest = "previous", 2, good.Digest
	f.consent = q
	check(q, "two", false)

	q = r
	q.Session, q.Operation, q.Expected = "fourth", "four", 4
	publish(4, "four")
	done := make(chan error, 1)
	go func() {
		_, updateErr := db.Exec("UPDATE drafts SET generation=5,published=5,digest=?", fmt.Sprintf("%064x", 5))
		done <- updateErr
	}()
	p, d, err = s.PinProgram(ctx, q, filepath.Join(root, q.Session))
	if updateErr := <-done; updateErr != nil {
		t.Fatal(updateErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if p.Status == "pinned" {
		check(q, "four", true)
	} else if p.Failure != "stale" || d.Path != "" {
		t.Fatal(p, d)
	}
	check(a, "one", true)
}

func TestProgramLaunchAcrossEdits(t *testing.T) {
	ctx := t.Context()
	s, f, first := newProgramStore(t)
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE queue(operation TEXT PRIMARY KEY, generation INTEGER)"); err != nil {
		t.Fatal(err)
	}
	apply := func(action string, g int64, status string) Result {
		t.Helper()
		r := first
		r.Scope, r.Session, r.Action, r.Expected = "edit", "editor", action, g
		r.Operation = fmt.Sprintf("%s-%d", action, g)
		got, err := s.Apply(ctx, r)
		if err != nil || got.Status != status {
			t.Fatal(r, got, err)
		}
		return got
	}
	noDisk := func(r Request, status, failure string) {
		t.Helper()
		got, d, err := s.PinProgram(ctx, r, filepath.Join(f.root, r.Session))
		if err != nil || got.Status != status || got.Failure != failure || got.Digest != "" || d != (vmimage.Disk{}) {
			t.Fatal(r, got, d, err)
		}
	}
	pin := func(r Request, want string, replay bool) string {
		t.Helper()
		got, d, err := s.PinProgram(ctx, r, filepath.Join(f.root, r.Session))
		pub := f.publications[r.Expected]
		if err != nil || got.Status != "pinned" || got.Replayed != replay || got.Generation != r.Expected || got.Digest != pub.Digest || got.Total != pub.Total {
			t.Fatal(r, got, err)
		}
		data, err := os.ReadFile(d.Path)
		if err != nil || string(data) != want {
			t.Fatal(d, string(data), err)
		}
		return d.Path
	}

	apply("edit", 0, "editing")
	noDisk(first, "pending", "")
	f.prepare(t, first, 1, "one")
	apply("finish", 1, "published")
	path := pin(first, "one", false)

	apply("edit", 1, "editing")
	stale := first
	stale.Session, stale.Operation = "late", "late"
	noDisk(stale, "failed", "stale")
	f.prepare(t, first, 2, "two")
	apply("finish", 2, "published")
	second := first
	second.Session, second.Operation, second.Expected = "second", "two", 2
	pin(second, "two", false)
	if err := os.Remove(filepath.Join(f.root, f.publications[1].Digest)); err != nil {
		t.Fatal(err)
	}
	if got := pin(first, "one", true); got != path {
		t.Fatalf("replayed path %q, want %q", got, path)
	}

	apply("edit", 2, "editing")
	f.snapshot.Generation = 3
	f.snapshot.Complete = false
	if got := apply("finish", 3, "failed"); got.Failure != "invalid" {
		t.Fatal(got)
	}
	third := first
	third.Session, third.Operation, third.Expected = "third", "three", 3
	noDisk(third, "failed", "selection-required")
	pin(second, "two", true)
}
