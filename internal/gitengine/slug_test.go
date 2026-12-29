package gitengine

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestSlugify(t *testing.T) {
	cases := []struct{ task, want string }{
		{"fix the auth bug", "fix-the-auth-bug"},
		{"Fix THE Auth Bug!", "fix-the-auth-bug"},
		{"  --weird__ / stuff  ", "weird-stuff"},
		{"añadir función", "a-adir-funci-n"},
		{"", ""},
		{"!!!", ""},
		{"---", ""},
		{"a", "a"},
		{"UPPER123lower", "upper123lower"},
		{"refactor the entire authentication subsystem", "refactor-the-entire-authentication-subsy"},
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa bbbb", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	}
	for _, c := range cases {
		if got := Slugify(c.task); got != c.want {
			t.Errorf("Slugify(%q) = %q, want %q", c.task, got, c.want)
		}
		if len(Slugify(c.task)) > maxSlugLen {
			t.Errorf("Slugify(%q) exceeds %d chars", c.task, maxSlugLen)
		}
	}
}

// The branch name is what a member reads in `git branch` and types into
// `git diff`, so the task leads and the session id comes only after it.
func TestBranchNamesLeadWithTheTask(t *testing.T) {
	const run = "run-7k2m9q4xbd"
	got := branchNames(domain.DefaultBranchPrefix, "fix the bug", run)
	want := []string{"cloudfield/fix-the-bug", "cloudfield/fix-the-bug-7k2m9q4xbd", "cloudfield/fix-the-bug-run-7k2m9q4xbd"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("branchNames = %q, want %q", got, want)
	}
}

func TestBranchNamesWithoutAUsableTask(t *testing.T) {
	const run = "run-7k2m9q4xbd"
	got := branchNames(domain.DefaultBranchPrefix, "!!!", run)
	want := []string{"cloudfield/7k2m9q4xbd", "cloudfield/run-7k2m9q4xbd"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("branchNames with empty slug = %q, want %q", got, want)
	}
}

func TestShortIDTakesTheRandomPart(t *testing.T) {
	if got := shortID("run-7k2m9q4xbd"); got != "7k2m9q4xbd" {
		t.Errorf("shortID of a typed id = %q, want its random part", got)
	}
	// Legacy ULIDs are timestamp-first, so two runs created in the same
	// millisecond share their leading characters. The tail is the part
	// that actually distinguishes them.
	const a = "01m0h6tym4y65102a721nq0jf3"
	const b = "01m0h6tym4y65102a721zzzzzz"
	if got := shortID(a); got != "nq0jf3" {
		t.Errorf("shortID of a legacy id = %q, want its random tail", got)
	}
	if shortID(a) == shortID(b) {
		t.Errorf("shortID collapsed two distinct runs to %q", shortID(a))
	}
	if got := shortID("r1"); got != "r1" {
		t.Errorf("shortID of a short id = %q, want it unchanged", got)
	}
}
