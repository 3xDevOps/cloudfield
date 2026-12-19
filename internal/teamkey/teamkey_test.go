package teamkey

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	valid := []string{"tlocal", "tabcdefghijkl", "t234567234567", "tzzzzzzzzzzzz", "ta2b3c4d5e6f7"}
	for _, s := range valid {
		k, err := Parse(s)
		if err != nil {
			t.Errorf("Parse(%q): %v", s, err)
		}
		if k.String() != s || !k.Valid() {
			t.Errorf("Parse(%q) = %q, valid %v", s, k, k.Valid())
		}
	}
	invalid := []string{
		"",
		"t",
		"local",
		"tlocal ",
		" tlocal",
		"TLOCAL",
		"tlocal\n",
		"tabcdefghijk",
		"tabcdefghijklm",
		"aabcdefghijkl",
		"tABCDEFGHIJKL",
		"tabcdefghij01",
		"tabcdefghij89",
		"tabcdefghi-kl",
		"tabcdefghi.kl",
		"tabcdefghi/kl",
		"tabcdefghi_kl",
		"tabcdefghijk\x00",
		"tabcdefghijé",
		"../../../etc/x",
		"tlocal/../tab",
	}
	for _, s := range invalid {
		k, err := Parse(s)
		if err == nil {
			t.Errorf("Parse(%q) = %q, want an error", s, k)
			continue
		}
		if k != "" {
			t.Errorf("Parse(%q) returned key %q with its error", s, k)
		}
		if Key(s).Valid() {
			t.Errorf("Key(%q).Valid() = true", s)
		}
	}
}

func TestParseErrorQuotesTheInput(t *testing.T) {
	_, err := Parse("Team A")
	if err == nil || !strings.Contains(err.Error(), `"Team A"`) {
		t.Fatalf("Parse error = %v, want the input quoted", err)
	}
}

// A missing key must never read as the self-hosted team.
func TestZeroKeyIsNotLocal(t *testing.T) {
	var k Key
	if k.Valid() {
		t.Fatal("the zero Key is valid")
	}
	if k == Local {
		t.Fatal("the zero Key equals Local")
	}
}

// An assigned key can never equal Local: their lengths differ.
func TestLocalIsNotAnAssignedKey(t *testing.T) {
	if len(Local) == assignedLen {
		t.Fatal("Local has the length of an assigned key")
	}
}
