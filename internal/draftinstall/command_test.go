package draftinstall

import (
	"slices"
	"strings"
	"testing"
)

func TestDraftInstallOnlyAcceptsTheFixedCommand(t *testing.T) {
	digest := strings.Repeat("a", 64)
	argv, err := Command("example-tool", "2.1+linux", digest)
	if err != nil || !Valid(argv) || !slices.Equal(argv[len(argv)-3:], []string{"example-tool", "2.1+linux", digest}) {
		t.Fatal("invalid command for a package")
	}
	for i := range argv[:5] {
		changed := slices.Clone(argv)
		changed[i] += " "
		if Valid(changed) {
			t.Fatalf("accepted changed command element %d", i)
		}
	}
	if Valid(append(argv, "extra")) || Valid(argv[:7]) {
		t.Fatal("accepted a different argument count")
	}
	for _, part := range []string{"", "..", "/abs", "../outside", "x/other", "--flag", "a b", "x\n", "a;false", "a$(id)", strings.Repeat("p", 129)} {
		_, badName := Command(part, "1", digest)
		_, badVersion := Command("example", part, digest)
		if badName == nil || badVersion == nil {
			t.Errorf("accepted invalid package component %q", part)
		}
	}
	for _, sum := range []string{"", digest[:63], strings.ToUpper(digest), digest + " "} {
		if _, err = Command("example", "1", sum); err == nil {
			t.Fatal("accepted invalid digest")
		}
	}
}
