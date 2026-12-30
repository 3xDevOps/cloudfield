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
	// Pi 1.12.0 writes the same text history in interactive and print modes.
	piTextHistory = `{"type":"session","version":3,"id":"` + id + `","timestamp":"2026-12-10T09:52:23.701Z","cwd":"/workspace"}
{"type":"model_change","id":"aaaaaaaa","parentId":null,"timestamp":"2026-12-10T09:52:23.800Z","provider":"local","modelId":"small"}
{"type":"thinking_level_change","id":"bbbbbbbb","parentId":"aaaaaaaa","timestamp":"2026-12-10T09:52:23.900Z","thinkingLevel":"off"}
{"type":"message","id":"cccccccc","parentId":"bbbbbbbb","timestamp":"2026-12-10T09:52:23.950Z","message":{"role":"system","content":"","sections":{"preamble":"Assistant","tools":"<tools>\n(none)\n\nAdditional tools may be available.\n</tools>","rules":"<rules>\nBe concise\n</rules>","docs":"<docs>\nDocumentation\n</docs>","model":"<model>\nsmall\n</model>","cwd":"<cwd>\n/workspace\n</cwd>"},"timestamp":1796896343950}}
{"type":"message","id":"11111111","parentId":"cccccccc","timestamp":"2026-12-10T09:52:24.000Z","message":{"role":"user","content":[{"type":"text","text":"hello"}],"timestamp":1796896344000}}
{"type":"message","id":"22222222","parentId":"11111111","timestamp":"2026-12-10T09:52:25.000Z","message":{"role":"assistant","content":[{"type":"text","text":"hi"}],"api":"openai-completions","provider":"local","model":"small","usage":{"input":2,"output":1,"cacheRead":0,"cacheWrite":0,"reasoning":0,"totalTokens":3,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0,"totalFromProvider":false}},"stopReason":"stop","timestamp":1796896345000,"responseId":"reply","responseModel":"small-v1","rawStopReason":"stop","durationMs":78,"thinkingLevel":"off"}}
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
	t.Run("minimal", func(t *testing.T) { testPiRoundTrip(t, history) })
	t.Run("structured", func(t *testing.T) { testPiRoundTrip(t, piTextHistory) })
}

func testPiRoundTrip(t *testing.T, history string) {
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

func TestPiRejectsInvalidMetadata(t *testing.T) {
	for label, edit := range map[string][2]string{
		"wrong directory":    {`<cwd>\n/workspace`, `<cwd>\n/other`},
		"missing preamble":   {`"preamble":"Assistant",`, ""},
		"custom section":     {`"preamble"`, `"custom"`},
		"duplicate section":  {`"preamble"`, `"preamble":"another","preamble"`},
		"nontext section":    {`"Assistant"`, `{"text":"other"}`},
		"tool declaration":   {`"sections":`, `"toolsAdded":[],"sections":`},
		"custom tool":        {`"sections":`, `"toolsAdded":[{"name":"custom","parameters":{"type":"object"}}],"sections":`},
		"altered defaults":   {`"sections":`, `"toolsAdded":[{"name":"read"},{"name":"bash"},{"name":"edit"},{"name":"write"}],"sections":`},
		"tool removal":       {`"sections":`, `"toolsRemoved":[{"name":"read"}],"sections":`},
		"user tools":         {`"role":"user"`, `"role":"user","toolsAdded":[]`},
		"tool call":          {`"type":"text","text":"hi"`, `"type":"toolCall","name":"bash"`},
		"tool list":          {`(none)`, `- write`},
		"settings":           {`"sections":`, `"settings":{},"sections":`},
		"unexpected auth":    {`"preamble":`, `"auth":{},"preamble":`},
		"unexpected content": {`"content":""`, `"content":"extra"`},
		"user metadata":      {`"role":"user"`, `"role":"user","rawStopReason":"stop"`},
		"assistant sections": {`"role":"assistant"`, `"role":"assistant","sections":{}`},
		"unknown stop":       {`"rawStopReason":"stop"`, `"rawStopReason":"tool_calls"`},
		"incomplete":         {`"stopReason":"stop"`, `"stopReason":"error"`},
		"reported model":     {`"small-v1"`, `{"id":"test"}`},
		"provider flag":      {`"totalFromProvider":false`, `"totalFromProvider":"false"`},
		"missing flag value": {`"totalFromProvider":false`, `"totalFromProvider":null`},
		"case":               {`"totalFromProvider"`, `"TotalFromProvider"`},
	} {
		data := strings.Replace(piTextHistory, edit[0], edit[1], 1)
		if (PiHistory{name, []byte(data)}).valid(id, "/workspace") {
			t.Error("accepted invalid history", label)
		}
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
