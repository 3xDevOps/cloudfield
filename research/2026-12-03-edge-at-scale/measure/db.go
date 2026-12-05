//go:build edgescale

package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // the driver the store uses

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
)

// storeDSN is the DSN of openRW in internal/edge/store/edgestore.go, so the
// second handle below has the store's pragmas.
func storeDSN(path string) string {
	return "file:" + url.PathEscape(path) +
		"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=temp_store(memory)&_txlock=immediate"
}

type sizes struct {
	File    int64
	Objects map[string]int64
}

func dbSizes(raw *sql.DB, path string) (sizes, error) {
	if _, err := raw.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return sizes{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return sizes{}, err
	}
	s := sizes{File: info.Size(), Objects: map[string]int64{}}
	rows, err := raw.Query(`SELECT name, SUM(pgsize) FROM dbstat GROUP BY name`)
	if err != nil {
		return s, nil // dbstat not compiled in: the file size stands alone
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var n int64
		if err := rows.Scan(&name, &n); err != nil {
			return sizes{}, err
		}
		s.Objects[name] = n
	}
	return s, rows.Err()
}

func timed(n int, op func(i int) error) (nsPerOp float64, p50, p99 time.Duration, err error) {
	lats := make([]time.Duration, 0, n)
	t0 := time.Now()
	for i := 0; i < n; i++ {
		t := time.Now()
		if err = op(i); err != nil {
			return 0, 0, 0, err
		}
		lats = append(lats, time.Since(t))
	}
	total := time.Since(t0)
	return float64(total.Nanoseconds()) / float64(n), percentile(lats, 0.5), percentile(lats, 0.99), nil
}

// cmdDB: bytes per row of edge.db, the cost of its hot writes with the
// store's own pragmas on this disk, and the time and blocking of a backup.
func cmdDB(args []string) error {
	fs := flag.NewFlagSet("db", flag.ExitOnError)
	outDir := fs.String("out", "out", "directory for raw output")
	n := fs.Int("rows", 10000, "rows per table")
	ops := fs.Int("ops", 2000, "operations per timed run")
	runs := fs.Int("runs", 3, "runs")
	sustain := fs.Duration("sustain", 10*time.Second, "length of each concurrent run")
	name := fs.String("name", "db", "output name")
	_ = fs.Parse(args)
	o, err := newOut(*outDir, *name)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("/tmp", "edgescale-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "edge.db")
	st, err := edgestore.Open(path)
	if err != nil {
		return err
	}
	defer st.Close()
	raw, err := sql.Open("sqlite", storeDSN(path))
	if err != nil {
		return err
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	pragmas := map[string]string{}
	for _, name := range []string{"journal_mode", "synchronous", "page_size", "wal_autocheckpoint", "busy_timeout", "foreign_keys"} {
		var v string
		if err := raw.QueryRow(`PRAGMA ` + name).Scan(&v); err != nil {
			return err
		}
		pragmas[name] = v
	}
	o.rec("pragmas", pragmas)

	// The disk's own fsync, for scale: 4 KiB appended and synced.
	f, err := os.Create(filepath.Join(dir, "fsync.probe"))
	if err != nil {
		return err
	}
	block := make([]byte, 4096)
	ns, p50, p99, err := timed(500, func(int) error {
		if _, err := f.Write(block); err != nil {
			return err
		}
		return f.Sync()
	})
	_ = f.Close()
	if err != nil {
		return err
	}
	o.rec("disk_fsync", map[string]any{"dir": dir, "ns_per_fsync": ns, "p50_ms": ms(p50), "p99_ms": ms(p99)})

	ctx := context.Background()
	now := time.Now()
	accounts := make([]edgeproto.Account, *n)
	rowIDs := make([]int64, *n)
	serverIDs := make([]string, *n)
	tokenHashes := make([]string, *n)
	sessionHashes := make([]string, *n)
	devKey := edgeproto.DeviceKeyLine(serverKey(-1).PublicKey())

	phase := func(name string, rows int, op func(i int) error) error {
		before, err := dbSizes(raw, path)
		if err != nil {
			return err
		}
		ns, p50, p99, err := timed(rows, op)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		after, err := dbSizes(raw, path)
		if err != nil {
			return err
		}
		objs := map[string]float64{}
		for k, v := range after.Objects {
			if d := v - before.Objects[k]; d != 0 {
				objs[k] = float64(d) / float64(rows)
			}
		}
		o.rec("rows", map[string]any{"what": name, "rows": rows, "file_bytes_before": before.File, "file_bytes_after": after.File,
			"file_bytes_per_row": float64(after.File-before.File) / float64(rows), "dbstat_bytes_per_row": objs,
			"ns_per_insert": ns, "p50_ms": ms(p50), "p99_ms": ms(p99), "inserts_per_second": 1e9 / ns})
		return nil
	}
	if err = phase("account (SignIn)", *n, func(i int) error {
		accounts[i] = edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: strconv.Itoa(9_000_000 + i),
			Login: "user" + strconv.Itoa(i), Email: "user" + strconv.Itoa(i) + "@example.test", Name: "User " + strconv.Itoa(i), IdentityAt: now}
		id, err := st.SignIn(ctx, accounts[i], now)
		rowIDs[i] = id
		return err
	}); err != nil {
		return err
	}
	if err = phase("server (RecordClaim)", *n, func(i int) error {
		serverIDs[i] = edgeproto.ServerID(serverKey(i).PublicKey())
		return st.RecordClaim(ctx, serverIDs[i], "srv-"+strconv.Itoa(i), edgeproto.PolicyAccount, edgeproto.AccountPrincipal(accounts[i]),
			edgestore.Enrollment{RelayOrigin: "https://relay.example.test", AgentVersion: "v0.0.0-edgescale", At: now}, now)
	}); err != nil {
		return err
	}
	if err = phase("device (CreateDeviceAuth+DecideDeviceAuth+RedeemDeviceAuth)", *n, func(i int) error {
		code, user := edgeproto.HashToken(edgeproto.NewToken()), edgeproto.HashToken(edgeproto.NewToken())
		if err := st.CreateDeviceAuth(ctx, edgestore.DeviceAuth{CodeHash: code, UserCodeHash: user, Label: "laptop-" + strconv.Itoa(i),
			Key: devKey, ClientAddr: "127.0.0.1", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
			return err
		}
		if err := st.DecideDeviceAuth(ctx, user, rowIDs[i], true, now); err != nil {
			return err
		}
		tokenHashes[i] = edgeproto.HashToken(edgeproto.NewToken())
		_, err := st.RedeemDeviceAuth(ctx, code, edgestore.Device{ID: edgeproto.NewConnID(), TokenHash: tokenHashes[i]}, false, now)
		return err
	}); err != nil {
		return err
	}
	if err = phase("browser session (CreateSession)", *n, func(i int) error {
		sessionHashes[i] = edgeproto.HashToken(edgeproto.NewToken())
		return st.CreateSession(ctx, edgeproto.NewConnID(), sessionHashes[i], rowIDs[i], "", now, now.Add(edgeproto.SessionIdle))
	}); err != nil {
		return err
	}
	if err = phase("account_reach (RecordReach, new pair)", *n, func(i int) error {
		return st.RecordReach(ctx, serverIDs[i], accounts[i])
	}); err != nil {
		return err
	}
	directory := func(i, members int) []edgeproto.DirectoryEntry {
		entries := make([]edgeproto.DirectoryEntry, members)
		for j := range entries {
			a := accounts[(i+j)%*n]
			entries[j] = edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: a.Provider, Subject: a.Subject, Role: "member"}
		}
		return entries
	}
	const members = 5
	dirServers := min(*n, 2000)
	if err = phase("directory of 5 members (ReplaceDirectory); bytes are per server", dirServers, func(i int) error {
		return st.ReplaceDirectory(ctx, serverIDs[i], directory(i, members))
	}); err != nil {
		return err
	}
	final, err := dbSizes(raw, path)
	if err != nil {
		return err
	}
	o.rec("total", map[string]any{"accounts": *n, "servers": *n, "devices": *n, "sessions": *n, "reach": *n, "directory_entries": dirServers * members, "file_bytes": final.File, "objects": final.Objects})

	month := time.Now().UTC().Format("2006-01")
	var builds atomic.Int64
	hot := []struct {
		name string
		op   func(i int) error
	}{
		{"UseDevice (write; twice per connection, once per API request)", func(int) error {
			_, err := st.UseDevice(ctx, tokenHashes[rand.IntN(*n)], "", time.Now())
			return err
		}},
		{"EnrollServer, new build (write; per enrollment that changes something)", func(int) error {
			_, _, err := st.EnrollServer(ctx, serverIDs[rand.IntN(*n)], "srv", edgeproto.PolicyAccount,
				edgestore.Enrollment{RelayOrigin: "https://relay.example.test", AgentVersion: "v0.0." + strconv.FormatInt(builds.Add(1), 10) + "-edgescale", At: time.Now()})
			return err
		}},
		{"ServerBlocked (read; once per enrollment)", func(int) error {
			_, err := st.ServerBlocked(ctx, serverIDs[rand.IntN(*n)])
			return err
		}},
		{"RecordReach (existing pair, no row change; once per connection)", func(int) error {
			i := rand.IntN(*n)
			return st.RecordReach(ctx, serverIDs[i], accounts[i])
		}},
		{"ServerAccess (read; twice per connection)", func(int) error {
			i := rand.IntN(*n)
			_, err := st.ServerAccess(ctx, serverIDs[i], accounts[i])
			return err
		}},
		{"AccountAccess (read; per servers list)", func(int) error {
			_, err := st.AccountAccess(ctx, accounts[rand.IntN(*n)])
			return err
		}},
		{"UseSession (write; per signed-in page)", func(int) error {
			_, err := st.UseSession(ctx, sessionHashes[rand.IntN(*n)], "", time.Now(), time.Now().Add(edgeproto.SessionIdle))
			return err
		}},
		{"AddEgress (write; once a minute)", func(int) error { return st.AddEgress(ctx, month, 1<<20) }},
		{"ReplaceDirectory of 5 members (write; at most once per 5 s per server)", func(int) error {
			i := rand.IntN(dirServers)
			return st.ReplaceDirectory(ctx, serverIDs[i], directory(i, members))
		}},
		{"SignIn of an existing account (write; per browser sign-in)", func(int) error {
			_, err := st.SignIn(ctx, accounts[rand.IntN(*n)], time.Now())
			return err
		}},
	}
	for _, h := range hot {
		for run := 1; run <= *runs; run++ {
			ns, p50, p99, err := timed(*ops, h.op)
			if err != nil {
				return fmt.Errorf("%s: %w", h.name, err)
			}
			o.rec("op", map[string]any{"op": h.name, "run": run, "ops": *ops, "ns_per_op": ns, "ops_per_second": 1e9 / ns, "p50_ms": ms(p50), "p99_ms": ms(p99)})
		}
	}
	// Sustained, from 8 goroutines, as concurrent requests reach the store.
	for _, h := range hot[:2] {
		for run := 1; run <= *runs; run++ {
			var count atomic.Int64
			var failed atomic.Int64
			stop := time.Now().Add(*sustain)
			var wg sync.WaitGroup
			for w := 0; w < 8; w++ {
				wg.Go(func() {
					for time.Now().Before(stop) {
						if h.op(0) != nil {
							failed.Add(1)
						} else {
							count.Add(1)
						}
					}
				})
			}
			wg.Wait()
			o.rec("sustained", map[string]any{"op": h.name, "run": run, "goroutines": 8, "seconds": sustain.Seconds(),
				"writes_per_second": float64(count.Load()) / sustain.Seconds(), "errors": failed.Load()})
		}
	}

	// Backup, as `aether-edge backup` takes it (cmd/aether-edge/data.go calls
	// edgestore.Backup), while a writer keeps using devices.
	quiet := make([]time.Duration, 0, 4096)
	for i := 0; i < 1000; i++ {
		t := time.Now()
		if err := hot[0].op(0); err != nil {
			return err
		}
		quiet = append(quiet, time.Since(t))
	}
	for run := 1; run <= *runs; run++ {
		var during []time.Duration
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
				}
				t := time.Now()
				if hot[0].op(0) == nil {
					during = append(during, time.Since(t))
				}
			}
		}()
		time.Sleep(200 * time.Millisecond)
		dst := filepath.Join(dir, "backup-"+strconv.Itoa(run)+".db")
		t := time.Now()
		_, err := edgestore.Backup(path, dst)
		took := time.Since(t)
		close(stop)
		<-done
		if err != nil {
			return err
		}
		info, _ := os.Stat(dst)
		sort.Slice(during, func(i, j int) bool { return during[i] < during[j] })
		o.rec("backup", map[string]any{"run": run, "source_bytes": final.File, "backup_bytes": info.Size(), "seconds": took.Seconds(),
			"writer_ops_during": len(during), "writer_p50_ms_during": ms(percentile(during, 0.5)), "writer_p99_ms_during": ms(percentile(during, 0.99)),
			"writer_max_ms_during": ms(during[len(during)-1]),
			"writer_p50_ms_quiet":  ms(percentile(quiet, 0.5)), "writer_p99_ms_quiet": ms(percentile(quiet, 0.99)), "writer_max_ms_quiet": ms(percentile(quiet, 1))})
	}
	return nil
}
