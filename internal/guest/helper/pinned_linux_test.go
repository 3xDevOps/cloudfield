package helper

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// The helper hands the file helper the home shares the kernel command line
// marks ",pinned", and no others; a malformed mark refuses the whole
// command line, as any malformed mount argument does.
func TestTheHelperReadsWhichHomeSharesArePinned(t *testing.T) {
	cases := []struct {
		name, cmdline string
		want          []int
		refused       bool
	}{
		{"two pinned logins", "cloudfield.mount=home,0,/root cloudfield.mount=home,1,/root/.claude/.credentials.json,pinned cloudfield.mount=home,3,/root/.gemini/oauth_creds.json,pinned", []int{1, 3}, false},
		{"a login not marked", "cloudfield.mount=home,0,/root cloudfield.mount=home,1,/root/.claude/.credentials.json", nil, false},
		{"a read-only login", "cloudfield.mount=home,1,/root/.claude/.credentials.json,ro", nil, false},
		{"a pinned mark on another volume", "cloudfield.mount=share,2,/repos/x,pinned", nil, false},
		{"pinned and read-only", "cloudfield.mount=home,1,/root/.claude/.credentials.json,pinned,ro", nil, true},
		{"a misspelt mark", "cloudfield.mount=home,1,/root/.claude/.credentials.json,pined", nil, true},
		{"a pinned source that is no index", "cloudfield.mount=home,one,/root/.claude/.credentials.json,pinned", nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := guest.ParseCmdline("console=hvc0 " + c.cmdline)
			if (err != nil) != c.refused {
				t.Fatalf("ParseCmdline error = %v, want refused %v", err, c.refused)
			}
			if got := homeShares(cfg.Mounts, func(m guest.Mount) bool { return m.Pinned }); !slices.Equal(got, c.want) {
				t.Errorf("pinned shares = %v, want %v", got, c.want)
			}
		})
	}
}
