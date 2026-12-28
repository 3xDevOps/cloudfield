package store

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A member who sent their Assistant a prompt, or whose Assistant raised a
// card, before the upgrade is enrolled by it; one with only a session that
// never took a prompt is not.
func TestUpgradeEnrolsMembersWhoAlreadyPromptedTheirAssistant(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	enrol := slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "ADD COLUMN first_prompt_at") })
	raw := openLegacy(t, path, enrol)
	members := []string{"keys", "queued", "carded", "unused", "never"}
	for _, id := range members {
		if _, err := raw.Exec(`INSERT INTO members (id, display_name, public_key, color, role, created_at) VALUES (?, ?, ?, '#e6194b', 'collaborator', 1)`,
			id, id, testKey(t, id)); err != nil {
			_ = raw.Close()
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	if _, err := raw.Exec(`
		INSERT INTO assistant_sessions (member_id, agent, harness_session_id, generation, updated_at)
			VALUES ('keys', 'claude', 'h-1', 2, 1), ('unused', 'claude', 'h-2', 1, 1);
		INSERT INTO assistant_prompt_keys (member_id, generation, key) VALUES ('keys', 2, 'p-1');
		INSERT INTO assistant_queue (id, member_id, generation, key, text, view, origin, state, sent, created_at, updated_at)
			VALUES ('aq-1', 'queued', 0, 'p-1', 'hello', '{}', '{}', 'done', 1, 1, 1),
			       ('aq-2', 'unused', 1, 'p-2', 'hello', '{}', '{}', 'failed', 0, 1, 1);
		INSERT INTO assistant_cards (id, member_id, generation, method, params, card, origin, state, created_at, expires_at, updated_at)
			VALUES ('card-1', 'carded', 0, 'run.launch', '{}', '{}', '{}', 'declined', 1, 2, 1);
	`); err != nil {
		_ = raw.Close()
		t.Fatalf("seed: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	want := map[string]bool{"keys": true, "queued": true, "carded": true}
	for _, id := range members {
		uses, err := db.UsesAssistant(context.Background(), domain.MemberID(id))
		if err != nil {
			t.Fatal(err)
		}
		if uses != want[id] {
			t.Fatalf("member %s enrolled after the upgrade = %v; want %v", id, uses, want[id])
		}
	}
}
