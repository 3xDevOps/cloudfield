package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v160 adds member_devices.signed_in_at: a device from before counts as
// vouched for at the upgrade, so its lease runs from then, whenever it
// last connected through the edge.
func TestDeviceSignedInMigrationFromV159(t *testing.T) {
	t.Parallel()
	const previous = 159
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', '', '#e6194b', 'admin', 1);
		INSERT INTO member_identities (provider, subject, member_id, login, created_at)
			VALUES ('github', '1', 'm1', 'ada', 1);
		INSERT INTO member_devices (id, member_id, provider, subject, credential, label, status, created_at, last_seen_at)
			VALUES ('seen', 'm1', 'github', '1', 'c1', 'a', 'approved', 1, 1),
			       ('unseen', 'm1', 'github', '1', 'c2', 'b', 'approved', 1, NULL);`); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	before := time.Now().Add(-time.Second)
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", previous, err)
	}
	defer func() { _ = db.Close() }()
	after := time.Now()
	for _, id := range []domain.DeviceID{"seen", "unseen"} {
		dev, err := db.GetDevice(context.Background(), id)
		if err != nil || dev.SignedInAt.Before(before) || dev.SignedInAt.After(after) {
			t.Fatalf("device %s after the migration = %+v, %v; want signed in between %v and %v", id, dev, err, before, after)
		}
	}
}
