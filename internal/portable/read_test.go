package portable

import (
	"slices"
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
	b, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, unknown, err := Read(append(b[:len(b)-2], []byte(`,"recipe":{},"files":[]}`)...))
	if err != nil || !slices.Equal(got.Preferences, f.Preferences) || len(got.Notes) != 1 || got.Notes[0].Text != f.Notes[0].Text ||
		!got.ExportedAt.Equal(f.ExportedAt) || !slices.Equal(unknown, []string{"files", "recipe"}) {
		t.Fatalf("Read = %+v, %q, %v", got, unknown, err)
	}
	for file, want := range map[string]string{
		`{"format":"cloudfield-export","version":2}`:                                 "the export file is version 2; this Cloudfield reads version 1, and a newer one may read it",
		`{"format":"cloudfield-export"}`:                                             "the export file names no version",
		`{"format":"other","version":1}`:                                             `not a Cloudfield export file: its format is not "cloudfield-export"`,
		`{"format":"cloudfield-export","version":1} {}`:                              "not a Cloudfield export file: data after the end of the JSON",
		`{"format":"cloudfield-export","version":1,"preferences":[{"id":"pref-1"}]}`: `the export file's preferences: json: unknown field "id"`,
	} {
		if _, _, err := Read([]byte(file)); err == nil || err.Error() != want {
			t.Errorf("Read(%s) = %v, want %q", file, err, want)
		}
	}
}
