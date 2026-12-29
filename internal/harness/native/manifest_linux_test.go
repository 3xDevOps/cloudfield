package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
)

func TestFrozenPi(t *testing.T) {
	s := Scope{Run: "run", Team: "team", Worker: "worker", ControllerRevision: 1, Attempt: 1, Generation: 1, Wake: 2, Image: artifact.Digest{1}, Adapter: "pi", Schema: 3, Mode: "acp", NativeID: id, CWD: "/workspace", ACPHistory: artifact.Digest{2}}
	_, pair, _ := strings.Cut(history, "\n")
	full := history + strings.NewReplacer(`"parentId":null`, `"parentId":"22222222"`, "11111111", "33333333", "22222222", "44444444").Replace(pair)
	src := home(t)
	if err := src.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for p, data := range map[string]string{dir + "/" + name: full, "unrelated": "excluded"} {
		if err := src.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	frozen, pin, err := Capture(src, s)
	if err != nil {
		t.Fatal(err)
	}
	if err = src.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(src.Name()); err != nil {
		t.Fatal(err)
	}
	dst := home(t)
	if err = frozen.Restore(dst, s, pin); err != nil {
		t.Fatal(err)
	}
	got, err := CapturePi(dst, id, s.CWD)
	if err != nil || string(got.Data) != full || got.Name != name || len(frozen.Objects) != 1 {
		t.Fatal("history mismatch", err)
	}
	empty := home(t)
	for _, change := range []func(*Scope){
		func(x *Scope) { x.Run += "2" }, func(x *Scope) { x.Team += "2" }, func(x *Scope) { x.Worker += "2" },
		func(x *Scope) { x.ControllerRevision++ }, func(x *Scope) { x.Attempt++ }, func(x *Scope) { x.Generation++ }, func(x *Scope) { x.Wake++ },
		func(x *Scope) { x.Image[0]++ }, func(x *Scope) { x.Adapter = "other" }, func(x *Scope) { x.Schema++ }, func(x *Scope) { x.Mode = "tui" }, func(x *Scope) { x.NativeID += "2" }, func(x *Scope) { x.CWD = "/other" }, func(x *Scope) { x.ACPHistory[0]++ },
	} {
		want := s
		change(&want)
		if frozen.Restore(empty, want, pin) == nil {
			t.Fatal("accepted different scope")
		}
	}
	for _, change := range []func(*Manifest){
		func(m *Manifest) { m.Version++ }, func(m *Manifest) { m.Files = append(m.Files, m.Files[0]) },
		func(m *Manifest) { m.Files[0].Size-- }, func(m *Manifest) { m.Files[0].Path = "../" + name },
	} {
		var m Manifest
		if err = json.Unmarshal(frozen.Record, &m); err != nil {
			t.Fatal(err)
		}
		change(&m)
		bad := frozen
		bad.Record, err = json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if bad.Restore(empty, s, sha256.Sum256(bad.Record)) == nil {
			t.Fatal("accepted invalid manifest")
		}
	}
	if frozen.Restore(empty, s, artifact.Digest{}) == nil {
		t.Fatal("accepted wrong pin")
	}
	for d, data := range frozen.Objects {
		frozen.Objects[d] = data[:len(history)]
		if frozen.Restore(empty, s, pin) == nil {
			t.Fatal("accepted lost tail")
		}
		data[len(data)-3] ^= 1
		frozen.Objects[d] = data
		if frozen.Restore(empty, s, pin) == nil {
			t.Fatal("accepted changed object")
		}
	}
	if _, err := empty.Stat(".pi"); !os.IsNotExist(err) {
		t.Fatal("wrote before validation")
	}
}

func checkFrozen(t *testing.T, src *os.Root, s Scope) (Frozen, artifact.Digest) {
	t.Helper()
	frozen, pin, err := Capture(src, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Scope){
		func(x *Scope) { x.Schema++ }, func(x *Scope) { x.Mode = "unknown" }, func(x *Scope) { x.ACPHistory = artifact.Digest{} },
	} {
		bad := s
		change(&bad)
		if _, _, err = Capture(src, bad); err == nil {
			t.Fatal("accepted unsupported scope")
		}
	}
	dst := home(t)
	for d, data := range frozen.Objects {
		delete(frozen.Objects, d)
		if frozen.Restore(dst, s, pin) == nil {
			t.Fatal("accepted missing object")
		}
		bad := append([]byte(nil), data...)
		if len(bad) > 0 {
			bad[0] ^= 1
		} else {
			bad = []byte{1}
		}
		frozen.Objects[d] = bad
		if frozen.Restore(dst, s, pin) == nil {
			t.Fatal("accepted altered object")
		}
		frozen.Objects[d] = data
	}
	var m Manifest
	if err = json.Unmarshal(frozen.Record, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Files) > 1 {
		m.Files[0], m.Files[1] = m.Files[1], m.Files[0]
		bad := frozen
		bad.Record, err = json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if bad.Restore(dst, s, sha256.Sum256(bad.Record)) == nil {
			t.Fatal("accepted unsorted manifest")
		}
	}
	return frozen, pin
}

func TestFrozenControllerHistory(t *testing.T) {
	src := home(t)
	if err := src.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := src.WriteFile(dir+"/"+name, []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "items.jsonl")
	log, err := acphost.OpenLogWithDurability(logPath, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"user", "assistant"} {
		msg := &acphost.Message{Role: role, Text: "text", Complete: true}
		if err = log.Append(&acphost.Item{Turn: 1, Kind: acphost.KindMessage, Message: msg}); err != nil {
			t.Fatal(err)
		}
	}
	if err = log.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	scope := Scope{Run: "run", Team: "team", Worker: "worker", ControllerRevision: 1, Attempt: 1, Generation: 1, Image: artifact.Digest{1}, Adapter: "pi", Schema: 3, Mode: "acp", NativeID: id, CWD: "/workspace", ACPHistory: sha256.Sum256(raw)}
	frozen, pin, err := Capture(src, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err = frozen.Verify(scope, pin, iotest.OneByteReader(bytes.NewReader(raw))); err != nil {
		t.Fatal(err)
	}
	if err = frozen.Verify(scope, pin, nil); err == nil {
		t.Fatal("accepted missing history")
	}
	if err = frozen.Verify(scope, pin, io.MultiReader(bytes.NewReader(raw), iotest.ErrReader(io.ErrUnexpectedEOF))); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("final read error", err)
	}
	end := bytes.IndexByte(raw, '\n') + 1
	for _, changed := range [][]byte{raw[:end], raw[:len(raw)-1], bytes.Replace(raw, []byte("text"), []byte("next"), 1), append(bytes.Clone(raw), '\n')} {
		if err = frozen.Verify(scope, pin, bytes.NewReader(changed)); err == nil {
			t.Fatal("accepted changed history")
		}
	}
	for _, changed := range [][]byte{
		nil, raw[:len(raw)-1], raw[end:], []byte("invalid\n"), bytes.Repeat([]byte("x"), acphost.MaxItemBytes+2),
		bytes.Replace(raw, []byte(`"seq":2`), []byte(`"seq":2,"_acphost_continues":{"seq":1}`), 1),
		bytes.Replace(raw, []byte(`"seq":1`), []byte(`"seq":1,"_acphost_checkpoint":{"last":{"seq":1}}`), 1),
	} {
		bad := scope
		bad.ACPHistory = sha256.Sum256(changed)
		f, p, captureErr := Capture(src, bad)
		if captureErr != nil {
			t.Fatal(captureErr)
		}
		if err = f.Verify(bad, p, bytes.NewReader(changed)); err == nil {
			t.Fatal("accepted incomplete record stream")
		}
	}
	for d := range frozen.Objects {
		delete(frozen.Objects, d)
	}
	if err = frozen.Verify(scope, pin, bytes.NewReader(raw)); err == nil {
		t.Fatal("accepted missing native history")
	}
	scope.Mode, scope.ACPHistory = "tui", artifact.Digest{}
	frozen, pin, err = Capture(src, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err = frozen.Verify(scope, pin, nil); err != nil {
		t.Fatal(err)
	}
	if err = frozen.Verify(scope, pin, bytes.NewReader(raw)); err == nil {
		t.Fatal("accepted unexpected history")
	}
}
