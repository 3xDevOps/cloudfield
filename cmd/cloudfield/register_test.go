package main

import (
	"errors"
	"fmt"
	"testing"
)

func TestNamesServerUpdateAcceptsBothSpellings(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"cloudfield", fmt.Errorf("method not found; an admin updates it with cloudfield server update"), true},
		{"cloudfield", fmt.Errorf("update the server with cloudfield server update"), true},
		{"other", errors.New("connection refused"), false},
		{"nil", nil, false},
	} {
		if got := namesServerUpdate(tc.err); got != tc.want {
			t.Errorf("%s: namesServerUpdate = %v, want %v", tc.name, got, tc.want)
		}
	}
}
