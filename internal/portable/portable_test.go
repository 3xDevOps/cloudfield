package portable

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// genericSecret is the gitleaks generic-api-key sample internal/secretscan
// tests with.
const genericSecret = "QmFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="

// The file keeps its key order and indent, leaves out what it was not asked
// for, and keeps an item the scanner flags out with its rule and place
// only.
func TestFileShape(t *testing.T) {
	include, err := Select([]string{SectionNotes})
	if err != nil {
		t.Fatal(err)
	}
	f := New(time.Date(2026, 12, 3, 10, 0, 0, 5, time.FixedZone("x", 3600)), "v0.11.0", include)
	f.AddNote("convention note in api", Note{Workspace: "api", Kind: "convention", Text: "Use bun in web/; never <npm>.", Scope: "member", PinnedForMe: true})
	f.AddNote("gotcha note in api", Note{Workspace: "api", Kind: "gotcha", Text: "Deploy with token=" + genericSecret, Scope: "workspace"})
	b, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "format": "cloudfield-export",
  "version": 1,
  "exported_at": "2026-12-03T09:00:00Z",
  "server_version": "v0.11.0",
  "scan": {
    "scanner": "gitleaks",
    "version": "` + f.Scan.Version + `"
  },
  "notes": [
    {
      "workspace": "api",
      "kind": "convention",
      "text": "Use bun in web/; never <npm>.",
      "files": [],
      "scope": "member",
      "pinned_for_me": true
    }
  ],
  "left_out": [
    {
      "item": "gotcha note in api",
      "reason": "secret detected at 0:13 (generic-api-key)"
    }
  ],
  "never_included": [
    "agent logins",
    "tokens",
    "signing keys",
    "workspace secrets",
    "notes other members wrote"
  ]
}
`
	if string(b) != want {
		t.Fatalf("file =\n%q\nwant\n%q", b, want)
	}
	if strings.Contains(string(b), genericSecret) {
		t.Fatal("the secret is in the file")
	}
	if _, err = Select([]string{"settings"}); err == nil {
		t.Fatal("Select accepted an unknown section")
	}
	if include, err = Select(nil); err != nil || !include[SectionRecipe] {
		t.Fatalf("Select(nil) = %v, %v; want the recipe among the default sections", include, err)
	}
	for content, want := range map[string]string{"export TOKEN=" + genericSecret + "\n": "secret detected at ", "\x00ELF": "binary file"} {
		f := New(time.Now(), "v0.11.0", include)
		f.SetRecipe("recipe", []byte(content))
		if f.Recipe != nil || len(f.LeftOut) != 1 || !strings.HasPrefix(f.LeftOut[0].Reason, want) {
			t.Errorf("SetRecipe(%q) = %+v, left out %+v; want it left out for %q", content, f.Recipe, f.LeftOut, want)
		}
	}
}

// A file over the limit fails and names its largest section and the
// --only that leaves it out.
func TestFileOverTheLimit(t *testing.T) {
	include, _ := Select(nil)
	f := New(time.Now(), "v0.11.0", include)
	f.AddPreference("preference", Preference{Text: "Prefer table output for lists"})
	text := strings.Repeat("Write tests first. ", 600)
	for len(f.Notes)*len(text) <= MaxBytes {
		f.AddNote("note", Note{Workspace: "api", Kind: "convention", Text: text, Scope: "workspace"})
	}
	_, err := f.Encode()
	var tooLarge *TooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Section != SectionNotes ||
		!strings.HasSuffix(err.Error(), "its largest section is notes, "+strconv.Itoa(tooLarge.SectionSize)+" bytes; leave it out with --only preferences") {
		t.Fatalf("Encode = %v, want notes named as the largest section", err)
	}
}
