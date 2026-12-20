package main

import (
	"strings"
	"testing"
)

func TestManyMountsWarnsAbove3000(t *testing.T) {
	if got := manyMounts([]byte(strings.Repeat("m\n", 3000))); got != "" {
		t.Fatalf("3000 mounts: %q, want no warning", got)
	}
	if got := manyMounts([]byte(strings.Repeat("m\n", 3001))); !strings.Contains(got, "has 3001 mounts") {
		t.Fatalf("3001 mounts: %q, want the warning", got)
	}
}
