// Scratch reviewer experiment, not part of the repository: N concurrent
// "enrollments" against one SQLite file opened with the edge store's DSN,
// each a read, the edge's no-op enroll UPDATE, and a read, under a 10 s
// deadline. Compares the unbounded pool with a bounded one.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

func main() {
	n := flag.Int("n", 3000, "concurrent enrollments")
	maxOpen := flag.Int("max", 0, "SetMaxOpenConns (0 = unbounded, as the edge)")
	dir := flag.String("dir", "/dev/shm", "directory for the db")
	tx := flag.Bool("tx", false, "also run a BEGIN IMMEDIATE transaction with a same-value UPDATE (owner report)")
	flag.Parse()
	path := fmt.Sprintf("%s/rvbench-%d.db", *dir, os.Getpid())
	defer os.Remove(path)
	defer os.Remove(path + "-wal")
	defer os.Remove(path + "-shm")
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=temp_store(memory)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		panic(err)
	}
	if *maxOpen > 0 {
		db.SetMaxOpenConns(*maxOpen)
		db.SetMaxIdleConns(*maxOpen)
	}
	if _, err := db.Exec(`CREATE TABLE servers (id TEXT PRIMARY KEY, name TEXT, access_policy TEXT, relay_origin TEXT, agent_version TEXT, enrolled_at INTEGER, owner INTEGER, blocked INTEGER)`); err != nil {
		panic(err)
	}
	for i := 0; i < *n; i++ {
		if _, err := db.Exec(`INSERT INTO servers (id, name, access_policy, owner, blocked) VALUES (?, ?, 'approved', 1, 0)`, fmt.Sprint("s", i), fmt.Sprint("n", i)); err != nil {
			panic(err)
		}
	}
	var ok, failed atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	var last atomic.Int64
	for i := 0; i < *n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			id := fmt.Sprint("s", i)
			var b int
			err := db.QueryRowContext(ctx, `SELECT blocked FROM servers WHERE id = ?`, id).Scan(&b)
			if err == nil {
				_, err = db.ExecContext(ctx, `UPDATE servers SET name = ?, access_policy = 'approved', relay_origin = COALESCE(NULL, relay_origin), agent_version = COALESCE(NULL, agent_version), enrolled_at = COALESCE(NULL, enrolled_at) WHERE id = ?`, fmt.Sprint("n", i), id)
			}
			if err == nil && *tx {
				var t *sql.Tx
				t, err = db.BeginTx(ctx, nil)
				if err == nil {
					_, err = t.ExecContext(ctx, `UPDATE servers SET owner = owner + 1 WHERE id = ?`, id)
					if err == nil {
						err = t.Commit()
					} else {
						_ = t.Rollback()
					}
				}
			}
			if err != nil {
				failed.Add(1)
				return
			}
			ok.Add(1)
			last.Store(int64(time.Since(start)))
		}(i)
	}
	wg.Wait()
	fmt.Printf("n=%d max=%d tx=%v ok=%d failed=%d last_ok=%.2fs total=%.2fs\n", *n, *maxOpen, *tx, ok.Load(), failed.Load(), time.Duration(last.Load()).Seconds(), time.Since(start).Seconds())
}
