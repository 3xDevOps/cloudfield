package harness

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Gemini CLI writes the messages it keeps through a compression again, and
// takes an interrupted turn back.
func TestGeminiCopy(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("the copy runs in Gemini CLI's node")
	}
	const conversation = "0b2f6b8e-3c1d-4f5a-9e7b-1a2b3c4d5e6f"
	const (
		start = `{"sessionId":"` + conversation + `","projectHash":"h"}` + "\n"
		one   = `{"id":"1","type":"user","content":[{"text":"one"}]}` + "\n" + `{"$set":{"lastUpdated":"1"}}` + "\n"
		reply = `{"id":"2","type":"gemini","content":"re one"}` + "\n"
		two   = `{"id":"3","type":"user","content":[{"text":"two"}]}` + "\n" + `{"$set":{"lastUpdated":"2"}}` + "\n"
	)
	for name, tc := range map[string]struct{ journal, id, listed, copied string }{
		"a reply before it":          {start + one + reply + two, "3", `[{"id":"1","text":"one","at":1},{"id":"3","text":"two","at":4}]`, `[{"id":"1","text":"one","at":1}]`},
		"only an interrupted one":    {start + one + `{"$rewindTo":"1"}` + "\n" + two, "3", `[{"id":"1","text":"one","at":1},{"id":"3","text":"two","at":4}]`, "empty"},
		"kept through a compression": {start + one + reply + `{"id":"4","type":"user","content":"summary"}` + "\n" + `{"id":"5","type":"user","content":[{"text":"one"}]}` + "\n" + `{"$patch":{"removeIds":["1","2"],"orderIds":["4","5"]}}` + "\n" + two, "3", `[{"id":"1","text":"one","at":1},{"id":"3","text":"two","at":7}]`, `[{"id":"1","text":"one","at":1}]`},
	} {
		t.Run(name, func(t *testing.T) {
			home, cwd := t.TempDir(), t.TempDir()
			if cwd, err = filepath.EvalSymlinks(cwd); err != nil {
				t.Fatal(err)
			}
			chats := filepath.Join(home, ".gemini", "tmp", "w", "chats")
			if err := os.MkdirAll(chats, 0o700); err != nil {
				t.Fatal(err)
			}
			projects, err := json.Marshal(map[string]any{"projects": map[string]string{cwd: "w"}})
			if err != nil {
				t.Fatal(err)
			}
			for path, text := range map[string]string{
				filepath.Join(home, ".gemini", "projects.json"):  string(projects),
				filepath.Join(chats, "session-1-0b2f6b8e.jsonl"): tc.journal,
			} {
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), node, "-e", geminiCopy, conversation)
			cmd.Dir, cmd.Stdin, cmd.Stderr = cwd, strings.NewReader(tc.id+"\n"), t.Output()
			// Node reads the home folder from USERPROFILE on Windows.
			cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home}
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			listed, copied, _ := strings.Cut(string(out), "\n")
			want := `"messages":` + tc.copied + "}"
			if tc.copied == "empty" {
				want = `{"empty":true}`
			}
			if listed != `{"messages":`+tc.listed+"}" || !strings.HasSuffix(strings.TrimSpace(copied), want) {
				t.Fatalf("listed %s and copied %s", listed, copied)
			}
		})
	}
}
