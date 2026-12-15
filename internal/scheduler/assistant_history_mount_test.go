package scheduler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAssistantContainerMountsNoHistory plans the container of a member
// with a current conversation, kept conversations and one-off logs: no
// mount reaches any of them.
func TestAssistantContainerMountsNoHistory(t *testing.T) {
	t.Parallel()
	assistantDir := filepath.Join(t.TempDir(), "assistant")
	e := newTestEnv(t, func(c *Config) {
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = assistantDir
	})
	withCoordination(t, e)
	member := filepath.Join(assistantDir, string(e.member.ID))
	kept := []string{filepath.Join(member, "items.jsonl"), filepath.Join(member, "history", "0.jsonl"), filepath.Join(member, "one-offs", "w1.jsonl")}
	for _, path := range kept {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cid, _, err := e.sched.createAssistantContainer(t.Context(), e.member.ID, assistantCreationKey(e.member.ID))
	if err != nil {
		t.Fatalf("createAssistantContainer: %v", err)
	}
	c, err := e.rt.get(cid)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range c.spec.Mounts {
		host := m.HostPath
		if resolved, resolveErr := filepath.EvalSymlinks(host); resolveErr == nil {
			host = resolved
		}
		for _, path := range kept {
			if resolved, resolveErr := filepath.EvalSymlinks(path); resolveErr == nil {
				path = resolved
			}
			if host == path || strings.HasPrefix(path, host+string(filepath.Separator)) {
				t.Errorf("mount %s at %s reaches %s", m.HostPath, m.ContainerPath, path)
			}
		}
	}
}
