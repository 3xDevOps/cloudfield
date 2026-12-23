package selfupdate

import "testing"

func TestCarriesACLIgnoresColorSettings(t *testing.T) {
	t.Setenv("CLICOLOR", "1")
	t.Setenv("CLICOLOR_FORCE", "1")
	t.Setenv("TERM", "xterm-256color")
	if why := aclReason(t.TempDir()); why != "" {
		t.Fatalf("a directory without an access list was refused: %s", why)
	}
}
