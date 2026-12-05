package sshd

import (
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
)

// audit.list narrowed to a method's security entries returns the sign-ins
// export that returned a file, as the dashboard's "Last sign-ins export"
// line reads it, and none of the dry runs or other calls after it.
func TestAuditListNarrowsToAMethodsSecurityEntries(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	homes, err := memberhome.New(filepath.Join(data, "homes"), filepath.Join(data, "caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Homes = homes })
	key, alice := addMember(t, e, "Alice", domain.RoleCollaborator, false)
	home, err := homes.Path(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, home, signinfile.ClaudeFile, `{"claudeAiOauth":{"refreshToken":"made-up-refresh"}}`)
	c := controlAs(t, e, key)
	var dry, res protocol.MemberSignInsExportResult
	if err = c.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{DryRun: true}, &dry); err != nil {
		t.Fatal(err)
	}
	if err = c.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{Passphrase: "made-up-passphrase-for-this-test", Inventory: dry.Inventory}, &res); err != nil {
		t.Fatal(err)
	}
	if err = c.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{DryRun: true}, &dry); err != nil {
		t.Fatal(err)
	}
	var all, narrowed protocol.AuditListResult
	if err = c.Call(protocol.MethodAuditList, protocol.AuditListParams{Method: protocol.MethodMemberSignInsExport}, &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Entries) != 3 {
		t.Fatalf("export entries = %+v, want both dry runs and the export", all.Entries)
	}
	if err = c.Call(protocol.MethodAuditList, protocol.AuditListParams{Method: protocol.MethodMemberSignInsExport, Security: true}, &narrowed); err != nil {
		t.Fatal(err)
	}
	if len(narrowed.Entries) != 1 || narrowed.Entries[0].Target != res.SHA256 || narrowed.Entries[0].Via != ViaCLI {
		t.Fatalf("security export entries = %+v, want only the export of %s", narrowed.Entries, res.SHA256)
	}
	if err = c.Call(protocol.MethodAuditList, protocol.AuditListParams{Method: protocol.MethodMemberSignInsImport, Security: true}, &narrowed); err != nil {
		t.Fatal(err)
	}
	if len(narrowed.Entries) != 0 {
		t.Fatalf("security import entries = %+v, want none", narrowed.Entries)
	}
}
