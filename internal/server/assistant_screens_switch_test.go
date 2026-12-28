package server

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func screensServer(t *testing.T, memory, screens bool) *Server {
	t.Helper()
	s, err := New(t.Context(), Config{DataDir: t.TempDir(), Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36",
		AssistantMemory: memory, AssistantScreens: screens})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// With -assistant-screens off, a server with -assistant-memory on announces
// what M1 announced and nothing more.
func TestAssistantScreensSwitchOffIsM1Behaviour(t *testing.T) {
	s := screensServer(t, true, false)
	f := memoryFeatures(t, s, memoryMember(t, s, "member-a"))
	if !slices.Contains(f, protocol.FeatureAssistantMemory) || slices.Contains(f, protocol.FeatureAssistantScreens) {
		t.Fatalf("features = %v; want assistant-memory without assistant-screens", f)
	}
}

// -assistant-screens takes effect only while -assistant-memory is on.
func TestAssistantScreensNeedsMemory(t *testing.T) {
	for _, tc := range []struct {
		name            string
		memory, screens bool
		announced       bool
	}{
		{"screens without memory", false, true, false},
		{"both on", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := screensServer(t, tc.memory, tc.screens)
			f := memoryFeatures(t, s, memoryMember(t, s, "member-a"))
			if got := slices.Contains(f, protocol.FeatureAssistantScreens); got != tc.announced {
				t.Fatalf("features = %v; assistant-screens announced %t, want %t", f, got, tc.announced)
			}
			if !tc.memory && slices.Contains(f, protocol.FeatureAssistantMemory) {
				t.Fatalf("features = %v; want no assistant-memory", f)
			}
		})
	}
}
