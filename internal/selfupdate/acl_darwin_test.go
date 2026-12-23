package selfupdate

import "testing"

func TestCarriesACLIgnoresColorSettings(t *testing.T) {
	t.Setenv("CLICOLOR", "1")
	t.Setenv("CLICOLOR_FORCE", "1")
	t.Setenv("TERM", "xterm-256color")
	if carriesACL(t.TempDir()) {
		t.Fatal("a directory without an access list was refused")
	}
}
