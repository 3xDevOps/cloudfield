package portable

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// Read takes back what Encode writes, names sections it does not know,
// and refuses a file it cannot trust whole, saying why.
func TestReadIsStrict(t *testing.T) {
	include, _ := Select(nil)
	f := New(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), "v0.11.0", include)
	f.AddPreference("preference", Preference{Text: "Prefer table output for lists", Workspace: "api"})
	f.AddNote("note", Note{Workspace: "api", Kind: "convention", Text: "Use bun in web/.", Scope: "workspace"})
	recipe := "#!/bin/sh -e\nsudo apt-get install -y postgresql-client\n"
	f.SetRecipe("recipe", []byte(recipe))
	b, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"lines": [
      "#!/bin/sh -e",
      "sudo apt-get install -y postgresql-client",
      ""
    ]`) {
		t.Fatalf("the recipe is not written as lines:\n%s", b)
	}
	got, unknown, err := Read(append(b[:len(b)-2], []byte(`,"logins":{},"settings":[]}`)...), true)
	if err != nil || !slices.Equal(got.Preferences, f.Preferences) || len(got.Notes) != 1 || got.Notes[0].Text != f.Notes[0].Text ||
		!got.ExportedAt.Equal(f.ExportedAt) || !slices.Equal(unknown, []string{"logins", "settings"}) || string(got.Recipe.Content()) != recipe {
		t.Fatalf("Read = %+v, %q, %v", got, unknown, err)
	}
	// Without recipe the key is left alone unread, whatever it holds;
	// a repeated top-level key is refused either way.
	for _, raw := range []string{`{"lines":["echo ok"]}`, `null`} {
		got, unknown, err = Read([]byte(`{"format":"cloudfield-export","version":1,"recipe":`+raw+`}`), false)
		if err != nil || got.Recipe != nil || !slices.Equal(unknown, []string{"recipe"}) {
			t.Errorf("Read(recipe %s) without recipe = %+v, %q, %v", raw, got, unknown, err)
		}
	}
	if _, _, err = Read([]byte(`{"format":"cloudfield-export","version":1,"recipe":null,"recipe":null}`), false); err == nil || !strings.Contains(err.Error(), "holds its recipe twice") {
		t.Errorf("a repeated recipe key without recipe = %v", err)
	}
	for file, want := range map[string]string{
		`{"format":"cloudfield-export","version":2}`:                                                                                              "the export file is version 2; this Cloudfield reads version 1, and a newer one may read it",
		`{"format":"cloudfield-export"}`:                                                                                                          "the export file names no version",
		`{"format":"other","version":1}`:                                                                                                          `not a Cloudfield export file: its format is not "cloudfield-export"`,
		`{"format":"cloudfield-export","version":1} {}`:                                                                                           "not a Cloudfield export file: data after the end of the JSON",
		`{"format":"cloudfield-export","version":1,"preferences":[{"id":"pref-1"}]}`:                                                              "the export file's preferences: a key it does not have, or a value it cannot read, before byte 17",
		`{"format":"cloudfield-export","version":1,"exported_at":"secret-value"}`:                                                                 "the export file's exported_at: a key it does not have, or a value it cannot read, before byte 14",
		`{"format":"cloudfield-export","version":1,"notes":[{"text":1}]}`:                                                                         "the export file's notes: text has the wrong type at byte 10",
		"{\"format\":\"cloudfield-export\",\"version\":1,\"notes\":[{\"text\":\"caf\xe9\"}]}":                                                     "not a Cloudfield export file: it is not valid UTF-8",
		`{"format":"cloudfield-export","version":1,"notes":[{"workspace":"q","WORKSPACE":"b"}]}`:                                                  "the export file's notes: a key twice, or a key not written as cloudfield export writes it, before byte 29",
		`{"format":"cloudfield-export","version":1,"notes":[{"workspace":"q","workspace":"b"}]}`:                                                  "the export file's notes: a key twice, or a key not written as cloudfield export writes it, before byte 29",
		`{"format":"cloudfield-export","version":1,"notes":[{"ſcope":"member"}]}`:                                                                 "the export file's notes: a key twice, or a key not written as cloudfield export writes it, before byte 10",
		`{"format":"cloudfield-export","version":1,"scan":{"Scanner":"gitleaks"}}`:                                                                "the export file's scan: a key twice, or a key not written as cloudfield export writes it, before byte 10",
		`{"format":"cloudfield-export","version":1,"preferences":[` + strings.TrimSuffix(strings.Repeat("{},", MaxPreferenceItems+1), ",") + `]}`: "the export file's preferences hold more than 53773 items, more than an export file can",
		`{"format":"cloudfield-export","version":1,"files":[` + strings.TrimSuffix(strings.Repeat("{},", MaxFileItems+1), ",") + `]}`:             "the export file's files hold more than 22795 items, more than an export file can",
		`{"format":"cloudfield-export","version":1,"files":[{"agent":"claude","path":"CLAUDE.md","sha256":"00","lines":[]}]}`:                     "the export file's files: entry 1 does not match its sha256",
		`{"format":"cloudfield-export","version":1,"files":[{"agent":"claude","path":"settings.json","sha256":"","lines":[]}]}`:                   "the export file's files: entry 1 names an agent or path that is not on the allow list",
		`{"format":"cloudfield-export","version":1,"files":[{"agent":"claude","path":"CLAUDE.md","PATH":"settings.json"}]}`:                       "the export file's files: a key twice, or a key not written as cloudfield export writes it, before byte 44",
		`{"format":"cloudfield-export","version":1,"files":[{"agent":"claude","path":"CLAUDE.md","path":"settings.json"}]}`:                       "the export file's files: a key twice, or a key not written as cloudfield export writes it, before byte 44",
		`{"format":"cloudfield-export","version":1,"files":[{"agent":"claude","path":"commands/\ud800.md"}]}`:                                     "not a Cloudfield export file: an escaped UTF-16 surrogate without its pair at byte 86",
		`{"format":"cloudfield-export","version":1,"files":[{"agent":"claude","path":"CLAUDE.md","mode":"755"}]}`:                                 "the export file's files: a key it does not have, or a value it cannot read, before byte 52",
		`{"format":"cloudfield-export","version":1,"recipe":{"sha256":"00","lines":[]},"recipe":{"sha256":"01","lines":[]}}`:                      "the export file holds its recipe twice, before byte 86",
		`{"format":"cloudfield-export","version":1,"x":1,"x":2}`:                                                                                  "the export file holds a key twice, before byte 51",
		`{"format":"cloudfield-export","version":1,"recipe":{"sha256":"00","lines":["sudo rm -rf /"]}}`:                                           "the export file's recipe does not match its sha256",
		`{"format":"cloudfield-export","version":1,"recipe":{"lines":["sudo rm -rf /"]}}`:                                                         "the export file's recipe does not match its sha256",
		`{"format":"cloudfield-export","version":1,"recipe":{"sha256":"","lines":[],"mode":"755"}}`:                                               "the export file's recipe: a key it does not have, or a value it cannot read, before byte 37",
		`{"format":"cloudfield-export","version":1,"recipe":{"sha256":"","LINES":[]}}`:                                                            "the export file's recipe: a key twice, or a key not written as cloudfield export writes it, before byte 20",
	} {
		if _, _, err := Read([]byte(file), true); err == nil || err.Error() != want {
			t.Errorf("Read(%.80s) = %v, want %q", file, err, want)
		}
	}
	if _, _, err := Read([]byte(`{"format":"cloudfield-export","version":1,"notes":[`+strings.TrimSuffix(strings.Repeat("{},", MaxNoteItems), ",")+`]}`), true); err != nil {
		t.Errorf("Read of %d notes = %v", MaxNoteItems, err)
	}
}

// A browser keeps an escaped half of a surrogate pair and Go reads it as
// U+FFFD, so "team\ud800" and "team\ufffd" would be one workspace here.
func TestReadRefusesHalfASurrogatePair(t *testing.T) {
	note := func(workspace string) []byte {
		return []byte(`{"format":"cloudfield-export","version":1,"notes":[{"workspace":"` + workspace + `","kind":"gotcha","text":"x","files":[],"scope":"workspace","pinned_for_me":false}]}`)
	}
	for workspace, at := range map[string]int{`team\ud800`: 69, `team\udc00`: 69, `\ud800\u0041`: 65, `\ud83d`: 65} {
		want := fmt.Sprintf("not a Cloudfield export file: an escaped UTF-16 surrogate without its pair at byte %d", at)
		if _, _, err := Read(note(workspace), true); err == nil || err.Error() != want {
			t.Errorf("Read(workspace %s) = %v, want %q", workspace, err, want)
		}
	}
	for workspace, want := range map[string]string{`\ud83d\ude00`: "\U0001F600", "team\ufffd": "team\ufffd", `\\ud800`: `\ud800`, `\ufffd`: "\ufffd"} {
		f, _, err := Read(note(workspace), true)
		if err != nil || f.Notes[0].Workspace != want {
			t.Errorf("Read(workspace %s) = %v, %v; want workspace %q", workspace, f, err, want)
		}
	}
}
