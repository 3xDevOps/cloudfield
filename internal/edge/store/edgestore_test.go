package edgestore

import (
	"context"
	"database/sql"
	"testing"
)

// Every connection, writer and reader, keeps SQLite's temporary tables and
// indexes in memory, so a read-only root filesystem cannot fail a query.
func TestTemporaryStorageIsInMemory(t *testing.T) {
	s := openStore(t)
	for _, db := range []*sql.DB{s.db, s.rdb} {
		db.SetMaxIdleConns(0)
		for range 3 {
			var mode int
			if err := db.QueryRowContext(context.Background(), `PRAGMA temp_store`).Scan(&mode); err != nil {
				t.Fatal(err)
			}
			if mode != 2 {
				t.Fatalf("PRAGMA temp_store = %d, want 2 (memory)", mode)
			}
		}
	}
}
