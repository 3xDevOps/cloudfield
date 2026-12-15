package server

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

func TestServerConfinedMailGate(t *testing.T) {
	if carryMail(nil) != nil {
		t.Fatal("a server without a carry service gave coordination a mail rule")
	}
	db, err := storetest.Open(t.TempDir() + "/cloudfield.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := carry.NewService(db, &carrytest.Marks{}, nil)
	if got := carryMail(svc); got != svc {
		t.Fatalf("coordination's mail rule = %v, want the carry service", got)
	}
}
