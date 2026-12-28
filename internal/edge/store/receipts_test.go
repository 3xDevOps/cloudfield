package edgestore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

func receiptStore(t *testing.T) (*Store, string, ProvisionReceipt) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "edge.db")
	s := openSteps(t, path, migrations)
	t.Cleanup(func() { closeStore(t, s) })
	a := edgeproto.Account{Provider: "github", Subject: "42", Login: "octo"}
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := s.SignIn(t.Context(), a, now); err != nil {
		t.Fatal(err)
	}
	return s, path, ProvisionReceipt{
		InstallationID: strings.Repeat("1", 32), ServerID: strings.Repeat("a", 26),
		StatementID: strings.Repeat("b", 26), Digest: strings.Repeat("c", 64), Owner: edgeproto.AccountPrincipal(a),
		IssuedAt: now, NotAfter: now.Add(time.Minute),
	}
}

func TestReceiptContinuity(t *testing.T) {
	for _, step := range []string{"remove", "transfer", "drop", "account block", "server block", "account deletion", "replace"} {
		t.Run(step, func(t *testing.T) {
			s, path, r := receiptStore(t)
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			check(CheckProvision(ctx, path, r.InstallationID, r.ServerID, r.Owner))
			check(s.InstallProvision(ctx, r))
			check(s.TransferOwner(ctx, r.ServerID, r.Owner))
			_, _, _, err := s.EnrollServer(ctx, r.ServerID, "test", edgeproto.PolicyApprovedDevices, Enrollment{}, true)
			check(err)
			got, err := ReadProvision(ctx, path, r.InstallationID, r.ServerID)
			if err != nil || got != r {
				t.Fatalf("read after enrollment: %+v, %v", got, err)
			}
			switch step {
			case "remove":
				check(s.DeleteServer(ctx, r.ServerID))
			case "transfer":
				other := edgeproto.Account{Provider: "github", Subject: "43", Login: "other"}
				_, err = s.SignIn(ctx, other, time.Now())
				check(err)
				check(s.TransferOwner(ctx, r.ServerID, edgeproto.AccountPrincipal(other)))
				check(s.TransferOwner(ctx, r.ServerID, r.Owner))
			case "drop":
				check(s.DropOwner(ctx, r.ServerID))
				check(s.TransferOwner(ctx, r.ServerID, r.Owner))
			case "account block":
				check(s.BlockAccount(ctx, "github", "42", time.Now()))
				check(s.UnblockAccount(ctx, "github", "42"))
			case "server block":
				check(s.BlockServer(ctx, r.ServerID, time.Now()))
				check(s.UnblockServer(ctx, r.ServerID))
			case "account deletion":
				_, err = s.DeleteAccount(ctx, "github", "42", time.Now)
				check(err)
				_, err = s.SignIn(ctx, edgeproto.Account{Provider: "github", Subject: "42", Login: "octo"}, time.Now())
				check(err)
				check(s.TransferOwner(ctx, r.ServerID, r.Owner))
			case "replace":
				_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO servers SELECT * FROM servers WHERE id = ?`, r.ServerID)
				check(err)
			}
			if step == "remove" || step == "server block" {
				if CheckProvision(ctx, path, strings.Repeat("2", 32), r.ServerID, r.Owner) == nil || s.InstallProvision(ctx, r) == nil {
					t.Fatal("previous installation was reused")
				}
				check(s.ProvisionServer(ctx, r.ServerID, r.Owner, time.Now()))
			}
			if got, err = ReadProvision(ctx, path, r.InstallationID, r.ServerID); err == nil || got != (ProvisionReceipt{}) {
				t.Fatalf("returned %v, %v", got, err)
			}
		})
	}
}

func TestReceiptAtomicInstall(t *testing.T) {
	s, path, r := receiptStore(t)
	ctx := t.Context()
	other := openSteps(t, path, migrations)
	defer closeStore(t, other)
	a, b := r, r
	b.InstallationID = strings.Repeat("2", 32)
	b.StatementID = strings.Repeat("d", 26)
	errs := make(chan error, 1)
	go func() { errs <- s.InstallProvision(ctx, a) }()
	errB := other.InstallProvision(ctx, b)
	errA := <-errs
	if (errA == nil) == (errB == nil) {
		t.Fatalf("first %v, second %v", errA, errB)
	}
	if errA != nil {
		a, b = b, a
	}
	if got, err := ReadProvision(ctx, path, a.InstallationID, a.ServerID); err != nil || got != a {
		t.Fatalf("winner: %v, %v", got, err)
	}
	if _, err := ReadProvision(ctx, path, b.InstallationID, b.ServerID); err == nil {
		t.Fatal("second receipt")
	}
	b.ServerID = strings.Repeat("e", 26)
	if CheckProvision(ctx, path, a.InstallationID, b.ServerID, b.Owner) == nil {
		t.Fatal("reserved installation id accepted")
	}
	b.StatementID = a.StatementID
	if s.InstallProvision(ctx, b) == nil {
		t.Fatal("statement used twice")
	}
	if _, err := s.Server(ctx, b.ServerID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("partial claim: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE provision_receipts SET not_after = ?`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadProvision(ctx, path, a.InstallationID, a.ServerID); err == nil {
		t.Fatal("expired receipt")
	}
}

func TestReceiptReadOnly(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "edge.db")
	check := func() {
		t.Helper()
		if _, err := ReadProvision(ctx, path, strings.Repeat("a", 32), strings.Repeat("b", 26)); err == nil {
			t.Fatal("unexpected receipt")
		}
	}
	check()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing database: %v", err)
	}
	old := migrations[:len(migrations)-1]
	closeStore(t, openSteps(t, path, old))
	check()
	if sch, err := ReadSchema(path); err != nil || sch.Version != len(old) {
		t.Fatalf("schema: %v, %v", sch, err)
	}
}

func TestReceiptBackupRequiresAwareRestore(t *testing.T) {
	s, path, r := receiptStore(t)
	if err := s.InstallProvision(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "copy.db")
	schema, err := Backup(path, backup)
	if err != nil {
		t.Fatal(err)
	}
	// Older restore commands check only the floor before copying the database.
	if schema.CompatFloor < 6 {
		t.Fatalf("schema %d could restore an active receipt", schema.CompatFloor)
	}
}

func TestReceiptInstallAfterMigration(t *testing.T) {
	s, path, r := receiptStore(t)
	ctx := t.Context()
	if err := CheckProvision(ctx, path, r.InstallationID, r.ServerID, r.Owner); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at, compat_floor)
 VALUES (?, unixepoch(), ?)`, SchemaVersion()+1, CompatFloor()); err != nil {
		t.Fatal(err)
	}
	if err := s.InstallProvision(ctx, r); err == nil {
		t.Error("accepted an order on a schema the reader cannot use")
	}
	if countRows(t, s, "servers") != 0 || countRows(t, s, "provision_receipts") != 0 {
		t.Fatal("installation changed the database")
	}
}

func TestReceiptRestore(t *testing.T) {
	s, path, r := receiptStore(t)
	ctx := t.Context()
	if err := s.InstallProvision(ctx, r); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "edge.db")
	staged, _, err := StageRestore(path, dst)
	if err != nil {
		t.Fatal(err)
	}
	if err = FinishRestore(staged, dst); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadProvision(ctx, dst, r.InstallationID, r.ServerID); err == nil {
		t.Fatal("restored a current receipt")
	}
	if _, err = ReadProvision(ctx, path, r.InstallationID, r.ServerID); err != nil {
		t.Fatal(err)
	}
}

func TestReceiptPreflightChanges(t *testing.T) {
	for _, change := range []string{"owner blocked", "server blocked", "same owner", "other kind", "owner removed"} {
		t.Run(change, func(t *testing.T) {
			s, path, r := receiptStore(t)
			ctx := t.Context()
			if err := CheckProvision(ctx, path, r.InstallationID, r.ServerID, r.Owner); err != nil {
				t.Fatal(err)
			}
			var err error
			switch change {
			case "owner blocked":
				err = s.BlockAccount(ctx, r.Owner.Provider, r.Owner.Subject, time.Now())
			case "server blocked":
				err = s.BlockServer(ctx, r.ServerID, time.Now())
			case "same owner":
				err = s.ProvisionServer(ctx, r.ServerID, r.Owner, time.Now())
			case "other kind":
				err = s.RecordClaim(ctx, r.ServerID, "local", edgeproto.PolicyAccount, r.Owner, Enrollment{}, time.Now(), false)
			case "owner removed":
				_, err = s.DeleteAccount(ctx, r.Owner.Provider, r.Owner.Subject, time.Now)
			}
			if err != nil {
				t.Fatal(err)
			}
			if CheckProvision(ctx, path, r.InstallationID, r.ServerID, r.Owner) == nil || s.InstallProvision(ctx, r) == nil {
				t.Fatal("accepted a change after preflight")
			}
			if _, err = ReadProvision(ctx, path, r.InstallationID, r.ServerID); err == nil {
				t.Fatal("unexpected receipt")
			}
		})
	}
}
