package runtime

import (
	"strings"
	"testing"
)

func TestLocalOnlyImage(t *testing.T) {
	tests := []struct {
		ref  string
		want bool
	}{
		{"cloudfield/member-m1:1", true},
		{"cloudfield/member-m1:42", true},
		{"ubuntu:24.04", false},
		{"busybox:1.36", false},
		// A registry-qualified reference is not a local Cloudfield tag even
		// when a path component is named "cloudfield".
		{"ghcr.io/cloudfield/ws-a1b2c3:1", false},
		{"cloudfield-tools:latest", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := LocalOnlyImage(tt.ref); got != tt.want {
			t.Errorf("LocalOnlyImage(%q) = %v, want %v", tt.ref, got, tt.want)
		}
	}
}

func TestPullRefusesLocalOnlyTag(t *testing.T) {
	// The nil client proves the daemon is never contacted: any pull
	// attempt would panic instead of returning.
	d := &Docker{}
	err := d.pull(t.Context(), "cloudfield/member-m1:7")
	if err == nil {
		t.Fatal("pull(local-only tag) = nil error, want error")
	}
	if !strings.Contains(err.Error(), "cloudfield/member-m1:7") {
		t.Errorf("pull error = %q, want the missing tag named", err)
	}
}
