//go:build edgescale

package main

import (
	"context"
	"database/sql"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
)

func init() { commands["writes"] = cmdWrites }

// cmdWrites: which store calls of one re-enrollment of a claimed server
// reach the disk. Each phase runs one call per seeded server; the WAL is
// truncated before it and its frame count read after it, so frames > 0
// means the calls committed pages (and fsynced, synchronous=FULL).
func cmdWrites(args []string) error {
	fs := flag.NewFlagSet("writes", flag.ExitOnError)
	outDir := fs.String("out", "out", "directory for raw output")
	n := fs.Int("n", 100, "servers, one call each per phase")
	root := fs.String("data-root", "/tmp", "parent of the database directory")
	_ = fs.Parse(args)
	o, err := newOut(*outDir, "verify-writes")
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
	ids, err := seed(dir, 0, *n, false)
	if err != nil {
		return err
	}
	raw, err := sql.Open("sqlite", storeDSN(path))
	if err != nil {
		return err
	}
	defer raw.Close()
	ctx := context.Background()
	entry := func(id *identity) []edgeproto.DirectoryEntry {
		return []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: id.account.Provider, Subject: id.account.Subject, Role: "admin"}}
	}
	phases := []struct {
		name string
		op   func(id *identity) error
	}{
		{"ServerBlocked (read)", func(id *identity) error { _, err := st.ServerBlocked(ctx, id.serverID); return err }},
		{"EnrollServer, values unchanged (no origin recording)", func(id *identity) error {
			_, _, err := st.EnrollServer(ctx, id.serverID, "srv-"+strconv.Itoa(id.idx), edgeproto.PolicyAccount, edgestore.Enrollment{})
			return err
		}},
		{"EnrollServer, origin recording", func(id *identity) error {
			_, _, err := st.EnrollServer(ctx, id.serverID, "srv-"+strconv.Itoa(id.idx), edgeproto.PolicyAccount,
				edgestore.Enrollment{RelayOrigin: "http://127.0.0.1:1", AgentVersion: "v0.0.0-edgescale", At: time.Now()})
			return err
		}},
		{"PendingDeletions (read)", func(id *identity) error { _, err := st.PendingDeletions(ctx, id.serverID); return err }},
		{"TransferOwner, same owner", func(id *identity) error {
			return st.TransferOwner(ctx, id.serverID, edgeproto.AccountPrincipal(id.account))
		}},
		{"ReplaceDirectory, 1 entry, first", func(id *identity) error { return st.ReplaceDirectory(ctx, id.serverID, entry(id)) }},
		{"ReplaceDirectory, 1 entry, same again", func(id *identity) error { return st.ReplaceDirectory(ctx, id.serverID, entry(id)) }},
	}
	for _, p := range phases {
		if _, err = raw.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			return err
		}
		ns, p50, p99, err := timed(len(ids), func(i int) error { return p.op(ids[i]) })
		if err != nil {
			return err
		}
		var busy, frames, done int
		if err = raw.QueryRow(`PRAGMA wal_checkpoint(PASSIVE)`).Scan(&busy, &frames, &done); err != nil {
			return err
		}
		o.rec("writes", map[string]any{"phase": p.name, "calls": len(ids), "wal_frames": frames, "frames_per_call": float64(frames) / float64(len(ids)),
			"ms_per_call": ns / 1e6, "p50_ms": ms(p50), "p99_ms": ms(p99), "data_root": *root})
	}
	return nil
}
