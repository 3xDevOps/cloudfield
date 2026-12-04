//go:build edgescale

package main

import (
	"context"
	"database/sql"
	"flag"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
)

func init() { commands["signin"] = cmdSignIn }

// cmdSignIn: the CPU cost of one Store.SignIn against the number of
// accounts, on tmpfs so the disk is not in it. The accounts are bulk
// inserted through a second handle in one transaction; only the timed
// sign-ins go through the store.
func cmdSignIn(args []string) error {
	fs := flag.NewFlagSet("signin", flag.ExitOnError)
	outDir := fs.String("out", "out", "directory for raw output")
	steps := fs.String("accounts", "1000,10000,100000,1000000", "account counts, ascending")
	ops := fs.Int("ops", 200, "sign-ins per timed run")
	runs := fs.Int("runs", 3, "runs")
	root := fs.String("data-root", "/dev/shm", "parent of the database directory")
	_ = fs.Parse(args)
	o, err := newOut(*outDir, "signin")
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(*root, "edgescale-")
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
	ctx := context.Background()
	have := 0
	account := func(i int) edgeproto.Account {
		return edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: strconv.Itoa(9_000_000 + i),
			Login: "user" + strconv.Itoa(i), Email: "user" + strconv.Itoa(i) + "@example.test", Name: "User " + strconv.Itoa(i)}
	}
	for _, n := range ints(*steps) {
		tx, err := raw.Begin()
		if err != nil {
			return err
		}
		now := time.Now().UnixNano()
		for ; have < n; have++ {
			a := account(have)
			if _, err = tx.Exec(`INSERT INTO accounts (public_id, provider, subject, email, login, name, created_at, identity_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				edgeproto.NewAccountID(), a.Provider, a.Subject, a.Email, a.Login, a.Name, now, now); err != nil {
				return err
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		for run := 1; run <= *runs; run++ {
			ns, p50, p99, err := timed(*ops, func(int) error {
				_, err := st.SignIn(ctx, account(rand.IntN(n)), time.Now())
				return err
			})
			if err != nil {
				return err
			}
			o.rec("signin", map[string]any{"accounts": n, "run": run, "ops": *ops, "ns_per_signin": ns, "p50_ms": ms(p50), "p99_ms": ms(p99), "data_root": *root})
		}
	}
	return nil
}
