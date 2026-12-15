package store

import (
	"errors"
	"testing"
	"time"
)

// TestCarryRepoCIKeepsScanReadAndStatementApart: each of the scan, the read
// and the statement updates only its own fields of a repository's row.
// A failed read keeps the read before it and records its time and error.
func TestCarryRepoCIKeepsScanReadAndStatementApart(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	at := time.UnixMilli(1_800_000_000_000).UTC()
	if _, err := db.CarryRepoCI(ctx, "acme/app"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown repository: %v", err)
	}
	if err := db.StateCarryRepoCI(ctx, "acme/app", "write", "mem-admin", at); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordCarryRepoScan(ctx, "acme/app", "abc123", true, false); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordCarryRepoRead(ctx, "acme/app", "read", "mem-1", at.Add(time.Minute), ""); err != nil {
		t.Fatal(err)
	}
	ci, err := db.CarryRepoCI(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	want := CarryRepoCI{Repository: "acme/app", Default: "read", ExplicitWrite: true, BaseCommit: "abc123", ReadBy: "mem-1", ReadAt: at.Add(time.Minute),
		Stated: "write", StatedBy: "mem-admin", StatedAt: at}
	if *ci != want {
		t.Fatalf("row = %+v, want %+v", *ci, want)
	}

	if err = db.RecordCarryRepoRead(ctx, "acme/app", "unknown", "mem-1", at.Add(2*time.Minute), "github.com did not answer"); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordCarryRepoScan(ctx, "acme/app", "def456", false, true); err != nil {
		t.Fatal(err)
	}
	if err = db.StateCarryRepoCI(ctx, "acme/app", "", "mem-admin", at.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	ci, err = db.CarryRepoCI(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	want = CarryRepoCI{Repository: "acme/app", Default: "read", Unparsed: true, BaseCommit: "def456", ReadBy: "mem-1", ReadAt: at.Add(2 * time.Minute),
		Error: "github.com did not answer", StatedBy: "mem-admin", StatedAt: at.Add(3 * time.Minute)}
	if *ci != want {
		t.Fatalf("row = %+v, want %+v", *ci, want)
	}

	if err := db.StateCarryRepoCI(ctx, "acme/app", "admin", "mem-admin", at); err == nil {
		t.Fatal("a statement other than read or write was stored")
	}
}
