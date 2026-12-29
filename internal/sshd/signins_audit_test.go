package sshd

import (
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/signinfile"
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
	e := newScopedTestEnv(t, func(c *Config) { c.Homes = homes })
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
	if len(narrowed.Entries) != 1 || narrowed.Entries[0].Target != res.SHA256 || narrowed.Entries[0].Via != ViaCLI || !narrowed.Entries[0].Security {
		t.Fatalf("security export entries = %+v, want only the export of %s", narrowed.Entries, res.SHA256)
	}
	// A super admin reads every member's entries; mine keeps only their own,
	// so another member's cannot push theirs off the page.
	var admin protocol.AuditListResult
	if err = controlClient(t, e).Call(protocol.MethodAuditList, protocol.AuditListParams{Method: protocol.MethodMemberSignInsExport, Security: true}, &admin); err != nil {
		t.Fatal(err)
	}
	if len(admin.Entries) != 1 || admin.Entries[0].MemberID != string(alice.ID) {
		t.Fatalf("a super admin's security export entries = %+v, want Alice's", admin.Entries)
	}
	if err = controlClient(t, e).Call(protocol.MethodAuditList, protocol.AuditListParams{Method: protocol.MethodMemberSignInsExport, Security: true, Mine: true}, &admin); err != nil {
		t.Fatal(err)
	}
	if len(admin.Entries) != 0 {
		t.Fatalf("a super admin's own security export entries = %+v, want none", admin.Entries)
	}
	if err = c.Call(protocol.MethodAuditList, protocol.AuditListParams{Method: protocol.MethodMemberSignInsImport, Security: true}, &narrowed); err != nil {
		t.Fatal(err)
	}
	if len(narrowed.Entries) != 0 {
		t.Fatalf("security import entries = %+v, want none", narrowed.Entries)
	}
}
