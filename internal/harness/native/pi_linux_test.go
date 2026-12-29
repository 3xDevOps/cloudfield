package native

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	id      = "11111111-1111-4111-8111-111111111111"
	dir     = ".pi/agent/sessions/--workspace--"
	name    = "2026-12-10T09-52-23-701Z_" + id + ".jsonl"
	history = `{"type":"session","version":3,"id":"` + id + `","cwd":"/workspace","timestamp":"2026-12-10T09:52:23.701Z"}
{"type":"message","id":"11111111","parentId":null,"timestamp":"2026-12-10T09:52:24.000Z","message":{"role":"user","content":"hello","timestamp":1796896344000}}
{"type":"message","id":"22222222","parentId":"11111111","timestamp":"2026-12-10T09:52:25.000Z","message":{"role":"assistant","content":[{"type":"text","text":"hi"}],"api":"test","provider":"test","model":"test","usage":{"input":1,"output":1},"stopReason":"stop","timestamp":1796896345000}}
`
)

func home(t *testing.T) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestRestoreDirectories(t *testing.T) {
	dst := home(t)
	dirs := restoreDirs{}
	if err := checkDir(dst, dir, dirs); err != nil {
		t.Fatal(err)
	}
	want := restoreDirs{".": true, ".pi": true, ".pi/agent": true, ".pi/agent/sessions": true, dir: true}
	if !maps.Equal(dirs, want) {
		t.Fatalf("directories to sync: %v", dirs)
	}
	if err := dirs.sync(dst); err != nil {
		t.Fatal(err)
	}
	if err := dst.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := dirs.sync(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sync missing directory: %v", err)
	}
}

func TestPiRoundTrip(t *testing.T) {
	src := home(t)
	if err := src.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{dir + "/" + name: history, ".pi/agent/auth.json": "excluded", dir + "/other.jsonl": "unrelated"} {
		if err := src.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := CapturePi(src, id, "/other"); err == nil {
		t.Fatal("accepted different cwd")
	}
	h, err := CapturePi(src, id, "/workspace")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(src.Name()); err != nil {
		t.Fatal(err)
	}
	dst := home(t)
	digest := sha256.Sum256([]byte(history))
	if err = h.RestorePi(dst, id, "/workspace", [32]byte{}); err == nil {
		t.Fatal("accepted wrong digest")
	}
	if err = h.RestorePi(dst, id, "/workspace", digest); err != nil {
		t.Fatal(err)
	}
	if err = h.RestorePi(dst, id, "/workspace", digest); err == nil {
		t.Fatal("overwrote history")
	}
	got, err := CapturePi(dst, id, "/workspace")
	if err != nil || !bytes.Equal(got.Data, []byte(history)) {
		t.Fatal("recapture failed", err)
	}
	if err := filepath.WalkDir(dst.Name(), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && p != filepath.Join(dst.Name(), dir, name) {
			t.Error("unexpected file")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPiRejectsIncomplete(t *testing.T) {
	cases := map[string]string{
		"truncated":     strings.TrimSuffix(history, "\n"),
		"header only":   strings.Split(history, "\n")[0] + "\n",
		"missing reply": strings.Join(strings.Split(history, "\n")[:2], "\n") + "\n",
		"version":       strings.Replace(history, `"version":3`, `"version":4`, 1),
		"duplicate":     strings.Replace(history, `"version":3`, `"version":4,"version":3`, 1),
		"case":          strings.Replace(history, "version", "Version", 1),
		"parent":        strings.Replace(history, `"parentId":"11111111"`, `"parentId":"missing"`, 1),
		"tool":          strings.Replace(history, "text", "toolCall", 1),
		"cwd":           strings.Replace(history, "/workspace", "/other", 1),
		"unknown":       history + "{}\n",
	}
	for label, s := range cases {
		if (PiHistory{name, []byte(s)}).valid(id, "/workspace") {
			t.Error("accepted invalid history", label)
		}
	}
}

func TestPiRejectsLinks(t *testing.T) {
	r := home(t)
	if err := r.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile("other", []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Link("other", dir+"/"+name); err != nil {
		t.Fatal(err)
	}
	if _, err := CapturePi(r, id, "/workspace"); err == nil {
		t.Fatal("accepted hard link")
	}
	dst := home(t)
	if err := dst.Symlink(".", ".pi"); err != nil {
		t.Fatal(err)
	}
	if err := (PiHistory{name, []byte(history)}).RestorePi(dst, id, "/workspace", sha256.Sum256([]byte(history))); err == nil {
		t.Fatal("accepted directory link")
	}
}

func TestPiSessionSettings(t *testing.T) {
	header, rows, _ := strings.Cut(history, "\n")
	settings := `{"type":"model_change","id":"aaaaaaaa","parentId":null,"timestamp":"2026-12-10T09:52:23.800Z","provider":"local","modelId":"small"}
{"type":"thinking_level_change","id":"bbbbbbbb","parentId":"aaaaaaaa","timestamp":"2026-12-10T09:52:23.900Z","thinkingLevel":"medium"}
`
	rows = strings.Replace(rows, `"stopReason":"stop"`, `"stopReason":"stop","durationMs":123,"responseId":"reply","thinkingLevel":"low","providerThinkingLevel":"low"`, 1)
	rows = strings.Replace(rows, `"output":1`, `"output":1,"reasoning":0`, 1)
	session := header + "\n" + settings + strings.Replace(rows, `"parentId":null`, `"parentId":"bbbbbbbb"`, 1)
	h := PiHistory{Name: name, Data: []byte(session)}
	if !h.valid(id, "/workspace") {
		t.Fatal("initial model and thinking level")
	}
	for _, bad := range []string{header + "\n" + settings, strings.Replace(session, `"modelId":"small"`, `"modelId":""`, 1), strings.Replace(session, "bbbbbbbb", "aaaaaaaa", 1), strings.Replace(session, "medium", "", 1)} {
		h.Data = []byte(bad)
		if h.valid(id, "/workspace") {
			t.Fatal("incomplete settings")
		}
	}
}
