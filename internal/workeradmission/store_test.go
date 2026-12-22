package workeradmission

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// onFile starts h's Reader again on store, as a new process would.
func (h *harness) onFile(store FileStore) error {
	c := h.config(scope)
	c.Store = store
	r, err := New(c)
	if err == nil {
		h.r = r
	}
	return err
}

func TestFileStoreKeepsWhatSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admission.json")
	store := FileStore{Path: path}
	if _, found, err := store.Load(); err != nil || found {
		t.Fatalf("Load with no file = found %v, %v", found, err)
	}

	h := newHarness(t)
	if err := h.onFile(store); err != nil {
		t.Fatal(err)
	}
	h.install(v712())
	if err := h.superseded(8); err != nil {
		t.Fatal(err)
	}
	st, found, err := store.Load()
	if err != nil || !found {
		t.Fatalf("Load = found %v, %v", found, err)
	}
	if st.Scope != scope || st.BoundScope != scope || st.Bound != h712 || st.MinRevision != 8 || st.NeedLiveRead {
		t.Fatalf("loaded state: %+v", st)
	}
	if st.View == nil || !st.View.equal(v712()) {
		t.Fatalf("loaded view: %+v", st.View)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("the state file has mode %v", info.Mode().Perm())
	}

	// A new process on the same file keeps the floor: the view it held is
	// superseded, and a copy of it read again cannot reopen.
	if err = h.onFile(store); err != nil {
		t.Fatal(err)
	}
	h.wantAdmit("w1", ErrSuperseded)
	wantErr(t, h.current(h712, v712()), ErrStale)
	h.install(v813())
	if _, err = h.admit("w1"); err != nil {
		t.Fatal(err)
	}

	if err = h.unconfirmed(); err != nil {
		t.Fatal(err)
	}
	if st, _, err = store.Load(); err != nil || !st.NeedLiveRead || st.Bound != h813 {
		t.Fatalf("after recovery-unconfirmed: %+v, %v", st, err)
	}
}

func TestFileStoreRefusesWhatItCannotReadWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admission.json")
	store := FileStore{Path: path}
	if err := store.Save(State{Scope: scope, View: v712(), Bound: h712, BoundScope: scope, MinRevision: 7}); err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"an empty file":     "",
		"a cut file":        string(good[:len(good)/2]),
		"another version":   `{"version":2}`,
		"an unknown member": `{"version":1,"min_revision":9,"later":true}`,
		"a short digest":    `{"version":1,"bound":{"revision":7,"issuance":12,"sha256":"01"}}`,
		"a digest not hex":  `{"version":1,"bound":{"revision":7,"issuance":12,"sha256":"` + strings.Repeat("zz", 32) + `"}}`,
	} {
		if err = os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err = store.Load(); err == nil {
			t.Errorf("Load took %s", name)
		}
		if err = newHarness(t).onFile(store); err == nil {
			t.Errorf("a Reader started from %s", name)
		}
	}
}

func TestFileStoreKeepsTheOldStateWhenAWriteFails(t *testing.T) {
	dir := t.TempDir()
	store := FileStore{Path: filepath.Join(dir, "admission.json")}
	if err := store.Save(State{Scope: scope, Bound: h712, BoundScope: scope, MinRevision: 7}); err != nil {
		t.Fatal(err)
	}
	gone := FileStore{Path: filepath.Join(dir, "missing", "admission.json")}
	if err := gone.Save(State{Scope: scope, MinRevision: 9}); err == nil {
		t.Fatal("Save into a directory that does not exist returned nil")
	}
	st, found, err := store.Load()
	if err != nil || !found || st.MinRevision != 7 || st.Bound != h712 {
		t.Fatalf("after a failed write elsewhere: %+v, %v, %v", st, found, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("the state directory holds %d entries, want the state file alone", len(entries))
	}
}
