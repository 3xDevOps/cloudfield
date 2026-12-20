package edgestore

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

// A write whose caller set no deadline, as a signed-in page request, gives
// up after the busy timeout while another write holds the writer
// connection, as it did when it waited on SQLite's write lock.
func TestWriterWaitIsBounded(t *testing.T) {
	s := openStore(t)
	held, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close() //nolint:errcheck // test cleanup
	done := make(chan error, 1)
	go func() {
		_, useErr := s.UseSession(context.Background(), "token", "", time.Now(), time.Now())
		done <- useErr
	}()
	select {
	case err = <-done:
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("UseSession while the writer is held: %v, want ErrBusy", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("UseSession with no deadline still waits for the writer after 30s")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err = s.UseSession(ctx, "token", "", time.Now(), time.Now()); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrBusy) {
		t.Fatalf("UseSession past its own deadline: %v, want the caller's deadline", err)
	}
}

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
