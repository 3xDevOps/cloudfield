package cli

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/version"
)

func TestServerAdminFollowsTheServersRoleModel(t *testing.T) {
	access := []string{protocol.FeatureWorkspaceAccess}
	for name, tc := range map[string]struct {
		features []string
		role     string
		want     bool
	}{
		"old server admin":        {nil, "admin", true},
		"old server collaborator": {nil, "collaborator", false},
		"old server super admin":  {nil, "super_admin", true},
		"new server admin":        {access, "admin", false},
		"new server super admin":  {access, "super_admin", true},
		"new server collaborator": {access, "collaborator", false},
	} {
		info := protocol.ServerInfoResult{Features: tc.features, Member: protocol.Member{Role: tc.role}}
		if got := ServerAdmin(info); got != tc.want {
			t.Errorf("%s: ServerAdmin = %v, want %v", name, got, tc.want)
		}
	}
}

// A client with a build is warned by the same version comparison the
// server's gate refuses it by, while server.info carries no build.
func TestUpgradeRequiredFollowsTheServersGateWithABuild(t *testing.T) {
	oldVersion, oldBuild := version.Version, version.Build
	version.Version, version.Build = "v0.9.0-beta.2", "412"
	t.Cleanup(func() { version.Version, version.Build = oldVersion, oldBuild })
	info := protocol.ServerInfoResult{ServerVersion: "v0.9.0-nightly.10", MinClientVersion: "v0.9.0-nightly.10"}
	if UpgradeRequired(info) == nil {
		t.Fatal("no update-required warning for a client below the server's min_client_version")
	}
	info.MinClientVersion = "v0.9.0-beta.1"
	if perr := UpgradeRequired(info); perr != nil {
		t.Fatalf("warning %v for a client above min_client_version", perr)
	}
}

// The refusal is made here, not by the server, so it names only the
// command proven to run this binary, while its data keeps the one every
// client has.
func TestUpgradeRequiredNamesTheLocalCommand(t *testing.T) {
	oldVersion, oldSelf := version.Version, selfCommand
	t.Cleanup(func() { version.Version, selfCommand = oldVersion, oldSelf })
	version.Version = "v0.9.0-beta.2"
	for _, name := range []string{"cfd", "cloudfield"} {
		selfCommand = func() string { return name }
		perr := UpgradeRequired(protocol.ServerInfoResult{ServerVersion: "v0.9.0-beta.3", MinClientVersion: "v0.9.0-beta.3"})
		want := "this client is v0.9.0-beta.2 and the server runs v0.9.0-beta.3; update this client first: run `" + name +
			" update` (desktop or Android: Update in the app), then retry"
		if perr == nil || perr.Message != want {
			t.Fatalf("UpgradeRequired = %v, want %q", perr, want)
		}
		var data protocol.UpgradeRequiredData
		if err := json.Unmarshal(perr.Data, &data); err != nil || data.Command != protocol.UpdateCommand {
			t.Fatalf("data %s (%v), want command %q", perr.Data, err, protocol.UpdateCommand)
		}
	}
}
