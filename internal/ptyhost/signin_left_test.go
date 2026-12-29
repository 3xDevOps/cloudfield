package ptyhost

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A server that stopped during a sign-in left its transcript. The host
// lists those of one member by login, whichever of the transcript's files
// stayed, and none of a member whose id only starts with theirs, of a
// terminal, or of a sign-in that has a session.
func TestLeftSignInTranscriptsAreListedByMember(t *testing.T) {
	h, dir := newTestHost(t)
	for _, name := range []string{
		"login-signin-mem-a-lgn-one.cast",
		"login-signin-mem-a-lgn-one.screen",
		"login-signin-mem-a-lgn-two.~3.cast",
		"login-signin-mem-a-b-lgn-other.cast",
		"login-signin-mem-b-lgn-three.cast",
		"terminal-mem-a-main.cast",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("made-up\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	att := newFakeAtt()
	if err := h.StartSession(t.Context(), LoginSignInSession("mem-a", "lgn-live"), att); err != nil {
		t.Fatal(err)
	}
	left, err := h.LeftSignInTranscripts("mem-a")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(left)
	if want := []domain.LoginID{"lgn-one", "lgn-two"}; !slices.Equal(left, want) {
		t.Fatalf("left sign-in transcripts = %v; want %v", left, want)
	}
}
