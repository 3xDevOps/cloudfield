//go:build integration && linux

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// A systemdCase is one case of the server host move (plan
// docs/plans/2026-12-03-names-under-the-hood.md, The server host; trial
// research/2026-12-03-names-under-the-hood/trials/results-01-systemd.md)
// that runs against a released server.
type systemdCase struct {
	name string
	run  func(t *testing.T, h *systemdHost, bin systemdBinaries)
}

var systemdCases = []systemdCase{
	{name: "statedirectory-through-link", run: caseStateDirectoryThroughLink},
	{name: "dropin-under-alias", run: caseDropInUnderAlias},
	{name: "layout-h", run: caseLayoutH},
	{name: "slice-alias", run: caseSliceAlias},
	{name: "usermod-busy-user", run: caseUsermodBusyUser},
	{name: "restore-archive", run: caseRestoreArchive},
	{name: "undo-original-client", run: caseUndoOriginalClient},
	{name: "plain-dir-new-statedirectory", run: casePlainDirNewStateDirectory},
	{name: "downgrade-by-hand", run: caseDowngradeByHand},
	{name: "update-through-alias-released", run: caseUpdateThroughAliasReleased},
	{name: "tree-reads-cloudfield-db", run: caseTreeReadsCloudfieldDB},
	{name: "tree-rollback-old-record-through-link", run: caseTreeRollbackOldRecordThroughLink},
	{name: "guard-c-link-without-data", run: caseGuardCLinkWithoutData},
	{name: "guard-refusal-writes-nothing", run: caseGuardRefusalWritesNothing},
	{name: "downgrade-after-move", run: caseDowngradeAfterMove},
	{name: "tree-links-old-names", run: caseTreeLinksOldNames},
	{name: "guard-refusal-makes-no-old-names", run: caseGuardRefusalMakesNoOldNames},
	{name: "guard-a-plain-host-new-data-dir", run: caseGuardAPlainHostNewDataDir},
	{name: "guard-a-after-rmdir", run: caseGuardAAfterRmdir},
	{name: "guard-e-key-set-aside", run: caseGuardEKeySetAside},
	{name: "guard-key-under-other-name", run: caseGuardKeyUnderOtherName},
}

// TestIntegrationSystemdHostMove runs every case on every systemd version
// of the harness against a released server: CLOUDFIELD_SYSTEMD_FROM and
// CLOUDFIELD_SYSTEMD_CLIENT name its cloudfield-server and cloudfield binaries,
// CLOUDFIELD_SYSTEMD_PREVIOUS the cloudfield-server of the release before.
func TestIntegrationSystemdHostMove(t *testing.T) {
	bin := systemdBinaries{
		server:   os.Getenv(systemdFromEnv),
		client:   os.Getenv(systemdClientEnv),
		previous: os.Getenv(systemdPreviousEnv),
		tree:     os.Getenv(systemdTreeEnv),
		base:     os.Getenv(systemdBaseEnv),
	}
	if bin.server == "" || bin.client == "" {
		t.Skipf("set %s and %s to a released cloudfield-server and cloudfield", systemdFromEnv, systemdClientEnv)
	}
	if out, err := dockerOut("info", "--format", "{{.ServerVersion}}"); err != nil {
		t.Fatalf("%s and %s are set, but Docker does not answer: %v\n%s", systemdFromEnv, systemdClientEnv, err, out)
	}
	requireHostKernelUnchanged(t)
	removeExpiredSystemdHosts(t)
	for _, rel := range systemdReleasesToRun(t) {
		t.Run(rel.base, func(t *testing.T) {
			image := buildSystemdImage(t, rel)
			for _, c := range systemdCases {
				t.Run(c.name, func(t *testing.T) {
					h := startSystemdHost(t, rel, image)
					h.installRelease(bin)
					c.run(t, h, bin)
				})
			}
		})
	}
}

// caseStateDirectoryThroughLink: the released unit says
// StateDirectory=cloudfield. With /var/lib/cloudfield a link, 249 and 252 refuse
// to start it and 255 follows the link; a dangling link never makes an
// empty directory; StateDirectory=cloudfield, PR 2's unit text, starts on
// every version (trial S1).
func caseStateDirectoryThroughLink(t *testing.T, h *systemdHost, _ systemdBinaries) {
	key := h.hostKey("/var/lib/cloudfield")
	h.must(`systemctl stop cloudfield-server
mv /var/lib/cloudfield /var/lib/cloudfield
ln -s cloudfield /var/lib/cloudfield`)
	if h.systemd >= 255 {
		h.must("systemctl start cloudfield-server")
		h.waitServing("cloudfield-server")
	} else {
		h.startFails("cloudfield-server", 238)
		h.waitShell(time.Minute, "the STATE_DIRECTORY failure in the journal", "journalctl -u cloudfield-server -o cat | grep -F 'Failed at step STATE_DIRECTORY spawning /usr/local/bin/cloudfield-server: Not a directory'")
	}
	h.requireLink("/var/lib/cloudfield", "cloudfield")
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key after the link is %s, want %s", got, key)
	}

	h.must(`systemctl stop cloudfield-server
mv /var/lib/cloudfield /var/lib/cloudfield.aside`)
	h.startFails("cloudfield-server", 238)
	h.must("systemctl stop cloudfield-server")
	h.fails("test -e /var/lib/cloudfield")
	h.requireLink("/var/lib/cloudfield", "cloudfield")

	h.must(`mv /var/lib/cloudfield.aside /var/lib/cloudfield
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/cloudfield-server.service.d/statedir.conf
systemctl daemon-reload
` + startAfterReset)
	h.waitServing("cloudfield-server")
	h.requireLink("/var/lib/cloudfield", "cloudfield")
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key with StateDirectory=cloudfield is %s, want %s", got, key)
	}
}

// caseDropInUnderAlias: the release installs cloudfield-server.service with
// cloudfield-server.service as a link to it. Of two drop-ins with one file
// name, the real name's is read; the journal is kept only under the real
// name (trial S3, S4).
func caseDropInUnderAlias(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.requireLink("/etc/systemd/system/cloudfield-server.service", "cloudfield-server.service")
	h.must(`for n in cloudfield cloudfield; do
  mkdir -p /etc/systemd/system/$n-server.service.d
  printf '%s\n' '[Service]' "Environment=TRIAL_DROPIN_$n=1" > /etc/systemd/system/$n-server.service.d/trial.conf
done
systemctl daemon-reload`)
	paths := h.unit("cloudfield-server", "DropInPaths")
	if paths != "/etc/systemd/system/cloudfield-server.service.d/trial.conf" {
		t.Fatalf("DropInPaths through the alias = %q, want only the real name's drop-in", paths)
	}
	if got := h.unit("cloudfield-server", "Id"); got != "cloudfield-server.service" {
		t.Fatalf("Id through the alias = %q", got)
	}
	if got := h.must("journalctl -u cloudfield-server --no-pager"); got != "-- No entries --" {
		t.Fatalf("journalctl -u cloudfield-server = %q, want no entries", got)
	}
	h.waitShell(time.Minute, "the startup in the journal", "journalctl -u cloudfield-server -o cat | grep -F 'serving SSH on :2222'")
}

// caseLayoutH swaps the release's installed names by hand to layout H, the
// end state of the move with the release still running: the real unit
// cloudfield-server.service, cloudfield-server.service its alias, the real
// files cloudfield-server and cloudfield, and the data directory and
// database under the new names with links at the old ones (trial S2, S3,
// S4 on layout H, layout-h.sh as corrected). Named case dropin-own-name:
// a drop-in under the alias's directory with a file name of its own, and
// one through a link at the old directory name, are both read, unlike
// trial S3's reading that the alias's directory is ignored; and the
// running server gets a drop-in's Environment= line from the alias's
// directory, not only systemd's listing of the file.
func caseLayoutH(t *testing.T, h *systemdHost, bin systemdBinaries) {
	key := h.hostKey("/var/lib/cloudfield")
	h.must(layoutH + "\nsystemctl start cloudfield-server")
	h.waitServing("cloudfield-server")
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key on layout H is %s, want %s", got, key)
	}

	t.Run("unit-alias-calls", func(t *testing.T) {
		h := h.in(t)
		if got := h.unit("cloudfield-server", "Id"); got != "cloudfield-server.service" {
			t.Fatalf("Id by the old name = %q, want cloudfield-server.service", got)
		}
		for _, name := range []string{"cloudfield-server", "cloudfield-server"} {
			h.must(restartAfterReset + name)
			h.waitServing("cloudfield-server")
		}
		h.must("systemctl cat cloudfield-server >/dev/null")
		out := h.fails("systemctl enable cloudfield-server")
		if !strings.Contains(out, "Refusing to operate on alias name or linked unit file: cloudfield-server.service") {
			t.Fatalf("enable by the old name: %q", out)
		}
		if got := h.must("readlink /proc/$(systemctl show -p MainPID --value cloudfield-server)/exe"); got != "/usr/local/bin/cloudfield-server" {
			t.Fatalf("the unit runs %q, want /usr/local/bin/cloudfield-server", got)
		}
	})

	t.Run("journal-by-alias", func(t *testing.T) {
		h := h.in(t)
		h.must("pgrep -x cloudfield-serv")
		h.fails("pgrep -x cloudfield-server")
		pid := "$(systemctl show -p MainPID --value cloudfield-server)"
		if got := h.must("ps -o comm= -p " + pid); got != "cloudfield-serv" {
			t.Fatalf("ps -o comm= shows %q, want cloudfield-serv", got)
		}
		if got := h.must("ps -o args= -p " + pid); !strings.HasPrefix(got, "/usr/local/bin/cloudfield-server serve ") {
			t.Fatalf("ps -o args= shows %q, want /usr/local/bin/cloudfield-server serve ...", got)
		}
		cursor := h.must("journalctl -n 1 --show-cursor -o cat | sed -n 's/^-- cursor: //p'")
		h.must(restartAfterReset + "cloudfield-server")
		h.waitServing("cloudfield-server")
		after := "journalctl --after-cursor='" + cursor + "' -o cat "
		h.waitShell(time.Minute, "the startup in the journal under the real name", after+"-u cloudfield-server | grep -F 'serving SSH on :2222'")
		h.must(after + "_COMM=cloudfield-serv | grep -F 'serving SSH on :2222'")
		h.fails(after + "-u cloudfield-server | grep -F 'serving SSH on :2222'")
	})

	t.Run("dropin-own-name", func(t *testing.T) {
		h := h.in(t)
		h.must(`mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'Environment=TRIAL_OWN=1' > /etc/systemd/system/cloudfield-server.service.d/own.conf
systemctl daemon-reload`)
		if paths := h.unit("cloudfield-server", "DropInPaths"); !strings.Contains(paths, "/etc/systemd/system/cloudfield-server.service.d/own.conf") {
			t.Fatalf("a drop-in under the alias with a name of its own is not read: %q", paths)
		}
		h.must(`rm -r /etc/systemd/system/cloudfield-server.service.d
mkdir -p /etc/systemd/trial-linked
printf '%s\n' '[Service]' 'Environment=TRIAL_LINKED=1' > /etc/systemd/trial-linked/linked.conf
ln -s /etc/systemd/trial-linked /etc/systemd/system/cloudfield-server.service.d
systemctl daemon-reload`)
		if paths := h.unit("cloudfield-server", "DropInPaths"); !strings.Contains(paths, "/etc/systemd/trial-linked/linked.conf") {
			t.Fatalf("a drop-in through a link at the old directory name is not read: %q", paths)
		}
	})

	t.Run("dropin-setting-takes-effect", func(t *testing.T) {
		h := h.in(t)
		h.must(`rm -rf /etc/systemd/system/cloudfield-server.service.d
mkdir /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'Environment=TRIAL_SETTING=from-alias-dir' > /etc/systemd/system/cloudfield-server.service.d/operator.conf
systemctl daemon-reload
` + restartAfterReset + "cloudfield-server")
		h.waitServing("cloudfield-server")
		h.must("tr '\\0' '\\n' </proc/$(systemctl show -p MainPID --value cloudfield-server)/environ | grep -x TRIAL_SETTING=from-alias-dir")
	})

	// docs/install.md's by-hand rollback, read from the guide: its first
	// block stops the server and prints the swap record, and the block of
	// .prev moves whose targets are the record's binaries puts the release
	// back under the Cloudfield names in place of a new binary that cannot
	// start, the old names staying links. The .prev files hold the
	// release, as the release before would refuse its database without
	// the snapshot.
	t.Run("manual-rollback-cloudfield-names", func(t *testing.T) {
		h := h.in(t)
		guide, err := os.ReadFile("../../docs/install.md")
		if err != nil {
			t.Fatal(err)
		}
		var readRecord string
		moves := map[string]string{}
		move := regexp.MustCompile(`^sudo mv (\S+)\.prev (\S+)$`)
		for i, part := range strings.Split(string(guide), "```") {
			block, ok := strings.CutPrefix(part, "sh\n")
			if i%2 == 0 || !ok {
				continue
			}
			if strings.Contains(block, "systemctl stop cloudfield-server") && strings.Contains(block, "server-update/swap.json") {
				readRecord = block
			}
			var targets []string
			for line := range strings.Lines(strings.TrimSpace(block)) {
				m := move.FindStringSubmatch(strings.TrimSpace(line))
				if m == nil || m[1] != m[2] {
					targets = nil
					break
				}
				targets = append(targets, m[2])
			}
			if targets != nil {
				moves[strings.Join(targets, " ")] = block
			}
		}
		if readRecord == "" {
			t.Fatal("docs/install.md has no block that stops cloudfield-server and prints server-update/swap.json")
		}
		h.must(`cp /usr/local/bin/cloudfield-server /root/rollback.server
cp /usr/local/bin/cloudfield /root/rollback.client
mv /usr/local/bin/cloudfield-server /usr/local/bin/cloudfield-server.prev
mv /usr/local/bin/cloudfield /usr/local/bin/cloudfield.prev
printf '#!/bin/sh\nexit 1\n' >/usr/local/bin/cloudfield-server
printf '#!/bin/sh\nexit 1\n' >/usr/local/bin/cloudfield
chmod 755 /usr/local/bin/cloudfield-server /usr/local/bin/cloudfield
from=$(/root/rollback.server version | cut -d' ' -f2)
mkdir -p -m 0700 /var/lib/cloudfield/server-update
printf '{"phase":"verifying","from_version":"%s","to_version":"v0.0.0-cannot-start","binaries":["/usr/local/bin/cloudfield-server","/usr/local/bin/cloudfield"],"boots":0,"at":"%s","recorded":false}' "$from" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >/var/lib/cloudfield/server-update/swap.json`)
		var rec struct {
			Binaries []string `json:"binaries"`
		}
		out := h.must(strings.ReplaceAll(readRecord, "sudo ", ""))
		if err := json.Unmarshal([]byte(out), &rec); err != nil {
			t.Fatalf("the guide's record command printed %q: %v", out, err)
		}
		block, ok := moves[strings.Join(rec.Binaries, " ")]
		if !ok {
			t.Fatalf("docs/install.md has no block of .prev moves for the record's binaries %q", rec.Binaries)
		}
		h.must(strings.ReplaceAll(block, "sudo ", "") + startAfterReset)
		h.waitServing("cloudfield-server")
		h.must("cmp /usr/local/bin/cloudfield-server /root/rollback.server && cmp /usr/local/bin/cloudfield /root/rollback.client")
		h.requireLink("/usr/local/bin/cloudfield-server", "cloudfield-server")
		h.requireLink("/usr/local/bin/cloudfield", "cloudfield")
		h.must("test ! -e /usr/local/bin/cloudfield-server.prev && test ! -e /usr/local/bin/cloudfield.prev")
		if got := h.must("readlink /proc/$(systemctl show -p MainPID --value cloudfield-server)/exe"); got != "/usr/local/bin/cloudfield-server" {
			t.Fatalf("after the rollback the unit runs %q, want /usr/local/bin/cloudfield-server", got)
		}
		h.waitShell(time.Minute, "the release to close the trial", `grep -q '"phase":"rolled_back"' /var/lib/cloudfield/server-update/swap.json`)
	})

	// Trial U2: an update through the alias leaves the release before as
	// .prev under the real names; the documented manual rollback names the
	// old ones.
	t.Run("old-manual-rollback", func(t *testing.T) {
		if bin.previous == "" {
			t.Skipf("set %s to the cloudfield-server of the release before", systemdPreviousEnv)
		}
		h := h.in(t)
		h.copyIn(bin.previous, "/usr/local/bin/cloudfield-server.prev")
		h.must(`cp /usr/local/bin/cloudfield /usr/local/bin/cloudfield.prev
systemctl stop cloudfield-server`)
		out := h.fails("mv /usr/local/bin/cloudfield-server.prev /usr/local/bin/cloudfield-server")
		if !strings.Contains(out, "cannot stat '/usr/local/bin/cloudfield-server.prev'") {
			t.Fatalf("the documented rollback on layout H: %q", out)
		}
		h.requireLink("/usr/local/bin/cloudfield-server", "cloudfield-server")
		h.must(`mv /usr/local/bin/cloudfield-server.prev /usr/local/bin/cloudfield-server.prev
mv /usr/local/bin/cloudfield.prev /usr/local/bin/cloudfield.prev
mv /usr/local/bin/cloudfield-server.prev /usr/local/bin/cloudfield-server
mv /usr/local/bin/cloudfield.prev /usr/local/bin/cloudfield
` + startAfterReset)
		h.waitServing("cloudfield-server")
		h.must("test ! -L /usr/local/bin/cloudfield-server")
		if got := h.must("readlink /proc/$(systemctl show -p MainPID --value cloudfield-server)/exe"); got != "/usr/local/bin/cloudfield-server" {
			t.Fatalf("after the rollback the unit runs %q, want the release's /usr/local/bin/cloudfield-server", got)
		}
		h.copyIn(bin.previous, "/root/cloudfield-server.previous")
		h.must("cmp /usr/local/bin/cloudfield-server /root/cloudfield-server.previous")
	})
}

// layoutH swaps an installed release's names by hand, the server stopped
// and not started again (trial layout-h.sh as corrected, layout-h-u.sh).
const layoutH = `systemctl stop cloudfield-server
systemctl disable cloudfield-server
rm -f /etc/systemd/system/cloudfield-server.service
mv /etc/systemd/system/cloudfield-server.service /etc/systemd/system/cloudfield-server.service
ln -s cloudfield-server.service /etc/systemd/system/cloudfield-server.service
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'ExecStart=' 'ExecStart=/usr/local/bin/cloudfield-server serve --config /etc/cloudfield/server.conf' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/cloudfield-server.service.d/execstart.conf
rm -f /usr/local/bin/cloudfield-server
mv /usr/local/bin/cloudfield-server /usr/local/bin/cloudfield-server
ln -s cloudfield-server /usr/local/bin/cloudfield-server
rm -f /usr/local/bin/cloudfield
mv /usr/local/bin/cloudfield /usr/local/bin/cloudfield
ln -s cloudfield /usr/local/bin/cloudfield
mv /var/lib/cloudfield /var/lib/cloudfield
ln -s cloudfield /var/lib/cloudfield
mv /var/lib/cloudfield/cloudfield.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/cloudfield.db
systemctl daemon-reload
systemctl enable cloudfield-server`

// caseUpdateThroughAliasReleased: v0.9.0 installed as its install.sh
// leaves it, swapped to layout H with data-dir /var/lib/cloudfield, then
// its own updater to v0.10.0 through the alias: the real files are
// replaced and keep the links at the old names, .prev takes the real names
// and holds the v0.9.0 files, and the unit runs the new cloudfield-server
// (trial U1).
func caseUpdateThroughAliasReleased(t *testing.T, h *systemdHost, bin systemdBinaries) {
	if bin.previous == "" {
		t.Skipf("set %s to v0.9.0's cloudfield-server", systemdPreviousEnv)
	}
	h.copyIn(bin.server, "/root/cloudfield-server.release")
	h.copyIn(bin.previous, "/root/cloudfield-server.previous")
	h.must(`systemctl disable --now cloudfield-server
rm -f /usr/local/bin/cloudfield /usr/local/bin/cloudfield-server /usr/local/bin/cloudfield /usr/local/bin/cloudfield-server
rm -f /etc/systemd/system/cloudfield-server.service /etc/systemd/system/cloudfield-server.service
rm -rf /etc/cloudfield /var/lib/cloudfield
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/v0.9.0/scripts/install.sh | sh -s -- --version v0.9.0 --role none
cloudfield-server install >/dev/null
echo CLOUDFIELD_NO_UPDATE_CHECK=1 > /etc/cloudfield/cloudfield-server.env
systemctl daemon-reload
systemctl enable --now cloudfield-server`)
	h.waitServing("cloudfield-server")
	h.must("cmp /usr/local/bin/cloudfield-server /root/cloudfield-server.previous")
	h.linkClient()
	key := h.hostKey("/var/lib/cloudfield")
	h.must(layoutH + "\ncloudfield-server config set data-dir /var/lib/cloudfield >/dev/null\ncp /usr/local/bin/cloudfield /root/cloudfield.previous\nsystemctl start cloudfield-server")
	h.waitServing("cloudfield-server")
	h.copyIn(bin.client, "/root/cloudfield.release")

	h.must("cloudfield-server update --version v0.10.0")
	h.waitServing("cloudfield-server")
	h.requireLink("/usr/local/bin/cloudfield-server", "cloudfield-server")
	h.requireLink("/usr/local/bin/cloudfield", "cloudfield")
	h.requireLink("/var/lib/cloudfield/cloudfield.db", "cloudfield.db")
	h.must(`cmp /usr/local/bin/cloudfield-server /root/cloudfield-server.release
cmp /usr/local/bin/cloudfield-server.prev /root/cloudfield-server.previous
cmp /usr/local/bin/cloudfield /root/cloudfield.release
cmp /usr/local/bin/cloudfield.prev /root/cloudfield.previous
test ! -L /usr/local/bin/cloudfield-server.prev
test ! -L /usr/local/bin/cloudfield.prev
test ! -e /usr/local/bin/cloudfield-server.prev
test ! -e /usr/local/bin/cloudfield.prev`)
	if got := h.must("readlink /proc/$(systemctl show -p MainPID --value cloudfield-server)/exe"); got != "/usr/local/bin/cloudfield-server" {
		t.Fatalf("after the update the unit runs %q, want /usr/local/bin/cloudfield-server", got)
	}
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key after the update is %s, want %s", got, key)
	}
	out, err := h.run("trial", "cloudfield server update --status </dev/null")
	if err != nil || !strings.Contains(out, "applied v0.9.0 -> v0.10.0") {
		t.Fatalf("update status: %v %q", err, out)
	}
	if out, err = h.clientWorkspaces(); err != nil || !strings.Contains(out, "demo") {
		t.Fatalf("the client after the update: %v %q", err, out)
	}
}

// putTree stops the server on layout H and puts the cloudfield-server built
// from this tree in place of the release.
func (h *systemdHost) putTree(bin systemdBinaries) {
	h.t.Helper()
	if bin.tree == "" {
		h.t.Skipf("set %s to an cloudfield-server built from this tree", systemdTreeEnv)
	}
	h.copyIn(bin.tree, "/root/cloudfield-server.tree")
	h.must(layoutH + "\ncp /root/cloudfield-server.tree /usr/local/bin/cloudfield-server")
}

// caseTreeReadsCloudfieldDB: on layout H with the cloudfield.db link gone, the
// server built from this tree serves cloudfield.db with the original rows
// and key, and makes no cloudfield.db; the release would make a new, empty
// cloudfield.db there.
func caseTreeReadsCloudfieldDB(t *testing.T, h *systemdHost, bin systemdBinaries) {
	h.linkClient()
	key := h.hostKey("/var/lib/cloudfield")
	h.putTree(bin)
	h.must("rm /var/lib/cloudfield/cloudfield.db\nsystemctl start cloudfield-server")
	h.waitServing("cloudfield-server")
	if out, err := h.clientWorkspaces(); err != nil || !strings.Contains(out, "demo") {
		t.Fatalf("the pinned client on cloudfield.db: %v %q", err, out)
	}
	h.fails("test -e /var/lib/cloudfield/cloudfield.db")
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key %s, want %s", got, key)
	}
}

// caseTreeRollbackOldRecordThroughLink: on layout H, the release's updater
// would record the cloudfield.db link by name. That swap record and its
// snapshot, taken before a workspace is added, are planted as the release
// writes them, since the release cannot update to a build of this tree,
// with the server built from the tree as the release under trial. A socket holds the SSH port, so each of
// its starts migrates cloudfield.db and then fails, and the third rolls
// back. The release, then the tree's server again, serve the snapshot's
// workspaces, not one added after it, and cloudfield.db is still the link.
func caseTreeRollbackOldRecordThroughLink(t *testing.T, h *systemdHost, bin systemdBinaries) {
	const (
		record   = "/var/lib/cloudfield/server-update/swap.json"
		snapshot = "/var/lib/cloudfield/server-update/cloudfield.db.pre-update"
	)
	h.linkClient()
	h.copyIn(bin.server, "/root/cloudfield-server.release")
	h.must(`systemctl stop cloudfield-server
mkdir -p -m 0700 /var/lib/cloudfield/server-update
sqlite3 /var/lib/cloudfield/cloudfield.db "VACUUM INTO '` + snapshot + `'"
` + startAfterReset)
	h.waitServing("cloudfield-server")
	if out, err := h.run("trial", "cloudfield workspace add after-snapshot </dev/null"); err != nil {
		t.Fatalf("add a workspace after the snapshot: %v\n%s", err, out)
	}
	h.putTree(bin)
	h.must(`cp /root/cloudfield-server.release /usr/local/bin/cloudfield-server.prev
cp /usr/local/bin/cloudfield /usr/local/bin/cloudfield.prev
from=$(/root/cloudfield-server.release version | cut -d' ' -f2)
to=$(/usr/local/bin/cloudfield-server version | cut -d' ' -f2)
schema=$(sqlite3 -readonly /var/lib/cloudfield/cloudfield.db 'select max(version) from schema_migrations')
printf '{"phase":"verifying","from_version":"%s","to_version":"%s","binaries":["/usr/local/bin/cloudfield-server","/usr/local/bin/cloudfield"],"database":"/var/lib/cloudfield/cloudfield.db","snapshot":"%s","schema_before":%s,"boots":0,"at":"%s","recorded":false}' "$from" "$to" "` + snapshot + `" "$schema" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >` + record + `
printf '%s\n' '[Socket]' 'ListenStream=2222' >/etc/systemd/system/trial-hold.socket
printf '%s\n' '[Service]' 'ExecStart=/bin/sleep infinity' >/etc/systemd/system/trial-hold.service
systemctl daemon-reload
systemctl start trial-hold.socket
` + startAfterReset)
	h.waitShell(3*time.Minute, "the trial to roll back", `grep -q '"phase":"rolled_back"' `+record)
	h.must(`systemctl stop cloudfield-server trial-hold.socket
grep -q 'database restored to the copy taken at' ` + record + `
cmp /usr/local/bin/cloudfield-server /root/cloudfield-server.release
` + startAfterReset)
	h.waitServing("cloudfield-server")
	snapshotRows := func(server string) {
		t.Helper()
		out, err := h.clientWorkspaces()
		if err != nil || !strings.Contains(out, "demo") || strings.Contains(out, "after-snapshot") {
			t.Fatalf("%s after the rollback serves %v %q, want demo and not after-snapshot", server, err, out)
		}
	}
	snapshotRows("the release")
	h.must("systemctl stop cloudfield-server\ncp /root/cloudfield-server.tree /usr/local/bin/cloudfield-server\n" + startAfterReset)
	h.waitServing("cloudfield-server")
	snapshotRows("the tree's server")
	h.requireLink("/var/lib/cloudfield/cloudfield.db", "cloudfield.db")
	h.must("test -f /var/lib/cloudfield/cloudfield.db && test ! -L /var/lib/cloudfield/cloudfield.db && test ! -e " + snapshot)
}

// caseGuardCLinkWithoutData: on layout H with the data directory set aside,
// as with a data disk that is not mounted, the unit's
// StateDirectory=cloudfield leaves an empty /var/lib/cloudfield behind the
// /var/lib/cloudfield link. The server built from this tree refuses to start
// there (guard (c)) and makes no database or host key; the release would
// make both.
func caseGuardCLinkWithoutData(t *testing.T, h *systemdHost, bin systemdBinaries) {
	h.putTree(bin)
	h.must("mv /var/lib/cloudfield /var/lib/cloudfield.aside")
	h.startFails("cloudfield-server", 1)
	h.waitShell(time.Minute, "the refusal in the journal", "journalctl -u cloudfield-server -o cat | grep -F \""+guardCRefusal+"\"")
	h.must("test ! -e /var/lib/cloudfield/cloudfield.db && test ! -e /var/lib/cloudfield/ssh")
}

const guardCRefusal = "refusing to start: /var/lib/cloudfield is a link to cloudfield (/var/lib/cloudfield), and /var/lib/cloudfield/cloudfield.db does not exist; " +
	"a start would make a new database and host key. Check that the data disk is mounted: findmnt /var/lib/cloudfield"

// caseGuardRefusalWritesNothing: the released layout without the second
// names a start under systemd makes (the cloudfield-server and cloudfield
// links, the cloudfield-server.service alias), the server built from this
// tree as cloudfield-server, and /var/lib/cloudfield a link to an empty
// /var/lib/cloudfield, the data set aside. Guard (c) refuses, and the
// start has written nothing: the names stay absent and the data
// directories hold what they held.
func caseGuardRefusalWritesNothing(t *testing.T, h *systemdHost, bin systemdBinaries) {
	if bin.tree == "" {
		t.Skipf("set %s to an cloudfield-server built from this tree", systemdTreeEnv)
	}
	h.copyIn(bin.tree, "/root/cloudfield-server.tree")
	h.must(`systemctl stop cloudfield-server
rm -f /usr/local/bin/cloudfield-server /usr/local/bin/cloudfield /etc/systemd/system/cloudfield-server.service
cp /root/cloudfield-server.tree /usr/local/bin/cloudfield-server
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/cloudfield-server.service.d/state.conf
mv /var/lib/cloudfield /var/lib/cloudfield.aside
mkdir -m 700 /var/lib/cloudfield
ln -s cloudfield /var/lib/cloudfield
systemctl daemon-reload`)
	const listing = "find /usr/local/bin /etc/systemd/system /var/lib/cloudfield /var/lib/cloudfield /var/lib/cloudfield.aside -printf '%p %y %l %s\\n' | sort"
	before := h.must(listing)
	h.startFails("cloudfield-server", 1)
	h.waitShell(time.Minute, "the refusal in the journal", "journalctl -u cloudfield-server -o cat | grep -F \""+guardCRefusal+"\"")
	if after := h.must(listing); after != before {
		t.Fatalf("the refused start changed the host:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// caseGuardRefusalMakesNoOldNames: layout H without the old names, as in
// tree-links-old-names, and with the data set aside, as in
// guard-c-link-without-data. Guard (c) refuses the start of the server
// built from this tree, and the start has made none of cloudfield-server,
// cloudfield and cloudfield-server.service.
func caseGuardRefusalMakesNoOldNames(t *testing.T, h *systemdHost, bin systemdBinaries) {
	h.putTree(bin)
	h.must(`rm /usr/local/bin/cloudfield-server /usr/local/bin/cloudfield /etc/systemd/system/cloudfield-server.service
mv /var/lib/cloudfield /var/lib/cloudfield.aside
mkdir -m 700 /var/lib/cloudfield
systemctl daemon-reload`)
	const listing = "find /usr/local/bin /etc/systemd/system /var/lib/cloudfield /var/lib/cloudfield /var/lib/cloudfield.aside -printf '%p %y %l %s\\n' | sort"
	before := h.must(listing)
	h.startFails("cloudfield-server", 1)
	h.waitShell(time.Minute, "the refusal in the journal", "journalctl -u cloudfield-server -o cat | grep -F \""+guardCRefusal+"\"")
	if after := h.must(listing); after != before {
		t.Fatalf("the refused start changed the host:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// placeRefusal is the end of every refusal of guards (a) and (e): the
// docs/install.md section it sends the operator to.
const placeRefusal = `. See "Data under the other name or set aside" in docs/install.md`

// placeKey is what the same refusals say where a start would make a host key.
const placeKey = ", and every member's client would report a host key change"

// guideBlock is the one sh block of docs/install.md that holds text, less
// its sudo.
func guideBlock(t *testing.T, text string) string {
	t.Helper()
	guide, err := os.ReadFile("../../docs/install.md")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for i, part := range strings.Split(string(guide), "```") {
		if block, ok := strings.CutPrefix(part, "sh\n"); i%2 == 1 && ok && strings.Contains(block, text) {
			found = append(found, strings.ReplaceAll(block, "sudo ", ""))
		}
	}
	if len(found) != 1 {
		t.Fatalf("docs/install.md has %d sh blocks holding %q, want 1", len(found), text)
	}
	return found[0]
}

// paste runs block with sh without -e, as a shell runs lines pasted into it.
func (h *systemdHost) paste(block string) {
	h.t.Helper()
	h.must("sh -c " + shellquote.Quote(block))
}

// requireRefusal waits for the refusal in cloudfield-server's journal that
// starts with prefix and requires that it ends with suffix.
func (h *systemdHost) requireRefusal(prefix, suffix string) {
	h.t.Helper()
	if line := h.journalLine("cloudfield-server", prefix); !strings.HasSuffix(line, suffix) {
		h.t.Fatalf("refusal %q, want it to end %q", line, suffix)
	}
}

// caseGuardAPlainHostNewDataDir: the release's plain host, its real
// /var/lib/cloudfield holding the database and host key, with data-dir set to
// /var/lib/cloudfield and the server built from this tree as cloudfield-server.
// Guard (a) refuses and names what /var/lib/cloudfield holds: the start makes
// no /var/lib/cloudfield and leaves /var/lib/cloudfield a real directory
// holding what it held. With data-dir set back to the directory the server
// last ran on, the same server serves the pinned client on the original
// key. The release would make a new database and
// host key in /var/lib/cloudfield.
func caseGuardAPlainHostNewDataDir(t *testing.T, h *systemdHost, bin systemdBinaries) {
	if bin.tree == "" {
		t.Skipf("set %s to an cloudfield-server built from this tree", systemdTreeEnv)
	}
	h.linkClient()
	key := h.hostKey("/var/lib/cloudfield")
	h.copyIn(bin.tree, "/root/cloudfield-server.tree")
	h.must(`systemctl stop cloudfield-server
cloudfield-server config set data-dir /var/lib/cloudfield >/dev/null
cp /root/cloudfield-server.tree /usr/local/bin/cloudfield-server.new
mv /usr/local/bin/cloudfield-server.new /usr/local/bin/cloudfield-server`)
	const listing = "find /var/lib/cloudfield -printf '%p %y %l %s %T@\\n' | sort"
	before := h.must(listing)
	h.startFails("cloudfield-server", 1)
	h.requireRefusal("refusing to start: a start would make a new, empty database and a new host key in /var/lib/cloudfield"+placeKey+
		". Found: data-dir /var/lib/cloudfield does not exist; /var/lib/cloudfield holds cloudfield.db (modified ", ") and ssh/host_ed25519_key"+placeRefusal)
	h.must("test ! -e /var/lib/cloudfield")
	if after := h.must(listing); after != before {
		t.Fatalf("the refused start changed /var/lib/cloudfield:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	h.must("systemctl stop cloudfield-server\ncloudfield-server config set data-dir /var/lib/cloudfield >/dev/null\n" + startAfterReset)
	h.waitServing("cloudfield-server")
	if out, err := h.clientWorkspaces(); err != nil || !strings.Contains(out, "demo") {
		t.Fatalf("the pinned client after data-dir is set back: %v %q", err, out)
	}
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key %s, want %s", got, key)
	}
	h.must("test ! -e /var/lib/cloudfield")
}

// caseGuardAAfterRmdir: the release's plain host with its data moved to
// /var/lib/cloudfield and nothing at /var/lib/cloudfield, as the by-hand move
// leaves a host after its rmdir line, and the server built from this tree
// as cloudfield-server with data-dir /var/lib/cloudfield. systemd makes an empty
// /var/lib/cloudfield for StateDirectory=cloudfield; guard (a) refuses, names what
// /var/lib/cloudfield holds, makes no database or host key and leaves
// /var/lib/cloudfield as it was. The block of docs/install.md, "Undo a
// by-hand move of a plain directory", pasted as printed into the restart
// loop, brings the original key and rows back. The release would make both.
func caseGuardAAfterRmdir(t *testing.T, h *systemdHost, bin systemdBinaries) {
	if bin.tree == "" {
		t.Skipf("set %s to an cloudfield-server built from this tree", systemdTreeEnv)
	}
	h.linkClient()
	key := h.hostKey("/var/lib/cloudfield")
	h.copyIn(bin.tree, "/root/cloudfield-server.tree")
	h.must(`systemctl stop cloudfield-server
cp /root/cloudfield-server.tree /usr/local/bin/cloudfield-server
mv /var/lib/cloudfield /var/lib/cloudfield`)
	const listing = "find /var/lib/cloudfield -printf '%p %y %l %s %T@\\n' | sort"
	before := h.must(listing)
	h.startFails("cloudfield-server", 1)
	h.requireRefusal("refusing to start: a start would make a new, empty database and a new host key in /var/lib/cloudfield"+placeKey+
		". Found: data-dir /var/lib/cloudfield holds neither a database nor ssh/host_ed25519_key; /var/lib/cloudfield holds cloudfield.db (modified ", ") and ssh/host_ed25519_key"+placeRefusal)
	h.must(`test -d /var/lib/cloudfield && test ! -L /var/lib/cloudfield && test -z "$(ls -A /var/lib/cloudfield)"`)
	if after := h.must(listing); after != before {
		t.Fatalf("the refused start changed /var/lib/cloudfield:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	h.paste(guideBlock(t, "rmdir /var/lib/cloudfield"))
	h.waitServing("cloudfield-server")
	if out, err := h.clientWorkspaces(); err != nil || !strings.Contains(out, "demo") {
		t.Fatalf("the pinned client after the undo: %v %q", err, out)
	}
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key %s, want %s", got, key)
	}
}

// caseGuardEKeySetAside: on layout H, the live data set aside as each of
// the restore steps does, whole at /var/lib/cloudfield.before-restore and
// inside the directory at /var/lib/cloudfield/.before-restore, and a
// restored tree without ssh/; then both set-aside directories holding a key
// and a restored ssh/ without its key. Guard (e) refuses the start of the
// server built from this tree, lists the set-aside directories and makes
// no host key. In the first two, the block of docs/install.md, "Copy a
// set-aside host key back", pasted as printed into the restart loop with
// the directory just set aside as its first path, brings the key back, and
// the server serves the pinned client on the original key. The release
// would make a new host key.
func caseGuardEKeySetAside(t *testing.T, h *systemdHost, bin systemdBinaries) {
	h.linkClient()
	key := h.hostKey("/var/lib/cloudfield")
	h.putTree(bin)
	const printedPaths = " sh /var/lib/cloudfield.before-restore /var/lib/cloudfield &&"
	copyBack := guideBlock(t, printedPaths)
	for _, step := range []struct{ aside, setAside, found string }{
		{"/var/lib/cloudfield.before-restore", `mv /var/lib/cloudfield /var/lib/cloudfield.before-restore
cp -a /var/lib/cloudfield.before-restore /var/lib/cloudfield
rm -r /var/lib/cloudfield/ssh`, "/var/lib/cloudfield.before-restore holds cloudfield.db (modified "},
		{"/var/lib/cloudfield/.before-restore", `rm -r /var/lib/cloudfield.before-restore
mkdir /var/lib/cloudfield/.before-restore
mv /var/lib/cloudfield/ssh /var/lib/cloudfield/.before-restore/`, "/var/lib/cloudfield/.before-restore holds ssh/host_ed25519_key and no database"},
		{"", `cp -a /var/lib/cloudfield/.before-restore /var/lib/cloudfield.before-restore
rm /var/lib/cloudfield/ssh/host_ed25519_key`, "/var/lib/cloudfield.before-restore holds ssh/host_ed25519_key and no database, set aside by a restore; " +
			"/var/lib/cloudfield/.before-restore holds ssh/host_ed25519_key and no database"},
	} {
		h.must("systemctl stop cloudfield-server\n" + step.setAside)
		h.startFails("cloudfield-server", 1)
		refusal := h.journalLine("cloudfield-server", "refusing to start: a start would make a new host key in /var/lib/cloudfield"+placeKey+
			". Found: data-dir /var/lib/cloudfield holds cloudfield.db (modified ")
		if !strings.Contains(refusal, ") and no ssh/host_ed25519_key; "+step.found) || !strings.HasSuffix(refusal, ", set aside by a restore"+placeRefusal) {
			t.Fatalf("refusal %q, want it to list %q", refusal, step.found)
		}
		h.must("test ! -e /var/lib/cloudfield/ssh/host_ed25519_key")
		if step.aside == "" {
			continue
		}
		h.paste(strings.Replace(copyBack, printedPaths, " sh "+step.aside+" /var/lib/cloudfield &&", 1))
		h.waitServing("cloudfield-server")
		if out, err := h.clientWorkspaces(); err != nil || !strings.Contains(out, "demo") {
			t.Fatalf("the pinned client after the copy-back from %s: %v %q", step.aside, err, out)
		}
		if got := h.hostKey("/var/lib/cloudfield"); got != key {
			t.Fatalf("host key after the copy-back from %s is %s, want %s", step.aside, got, key)
		}
	}
}

// caseGuardKeyUnderOtherName: the release's plain host, its database
// backed up alone, as v0.10.0's documented list did, and restored into
// /var/lib/cloudfield while /var/lib/cloudfield keeps the host key and loses
// the database, with the server built from this tree as cloudfield-server.
// The start refuses and says a start on /var/lib/cloudfield would make a
// new host key; with data-dir then pointed at the restored database it
// refuses again and makes no key there. With data-dir set back and the
// backup restored into it, the server serves the backup on the original
// key. The tree's server before this case would start on
// /var/lib/cloudfield and make a new key.
func caseGuardKeyUnderOtherName(t *testing.T, h *systemdHost, bin systemdBinaries) {
	if bin.tree == "" {
		t.Skipf("set %s to an cloudfield-server built from this tree", systemdTreeEnv)
	}
	h.linkClient()
	key := h.hostKey("/var/lib/cloudfield")
	h.copyIn(bin.tree, "/root/cloudfield-server.tree")
	h.must(`systemctl stop cloudfield-server
cp /root/cloudfield-server.tree /usr/local/bin/cloudfield-server
cd / && tar czf /root/db.tgz var/lib/cloudfield/cloudfield.db
mkdir -m 700 /var/lib/cloudfield
tar xzf /root/db.tgz -C /var/lib/cloudfield --strip-components=3
rm /var/lib/cloudfield/cloudfield.db`)
	h.startFails("cloudfield-server", 1)
	h.requireRefusal("refusing to start: a start would make a new, empty database in /var/lib/cloudfield. Found: "+
		"data-dir /var/lib/cloudfield holds ssh/host_ed25519_key and no database; /var/lib/cloudfield holds cloudfield.db (modified ",
		") and no ssh/host_ed25519_key. A start on /var/lib/cloudfield would make a new host key"+placeKey+placeRefusal)
	h.must("systemctl stop cloudfield-server\ncloudfield-server config set data-dir /var/lib/cloudfield >/dev/null")
	h.startFails("cloudfield-server", 1)
	h.requireRefusal("refusing to start: a start would make a new host key in /var/lib/cloudfield"+placeKey+
		". Found: data-dir /var/lib/cloudfield holds cloudfield.db (modified ", ") and no ssh/host_ed25519_key; /var/lib/cloudfield holds ssh/host_ed25519_key and no database"+placeRefusal)
	h.must("test ! -e /var/lib/cloudfield/ssh && test ! -e /var/lib/cloudfield/cloudfield.db")
	h.must(`systemctl stop cloudfield-server
cloudfield-server config set data-dir /var/lib/cloudfield >/dev/null
mv /var/lib/cloudfield /var/lib/cloudfield.misplaced
tar xzf /root/db.tgz -C /
` + startAfterReset)
	h.waitServing("cloudfield-server")
	if out, err := h.clientWorkspaces(); err != nil || !strings.Contains(out, "demo") {
		t.Fatalf("the pinned client on the backup: %v %q", err, out)
	}
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key %s, want %s", got, key)
	}
}

// journalLine waits for the last line of unit's journal that holds text and
// returns it.
func (h *systemdHost) journalLine(unit, text string) string {
	h.t.Helper()
	grep := "journalctl -u " + unit + " -o cat | grep -F " + shellquote.Quote(text) + " | tail -n 1"
	h.waitShell(time.Minute, "the refusal in the journal", "test -n \"$("+grep+")\"")
	return h.must(grep)
}

// caseDowngradeAfterMove: the server built from this tree, started once on
// layout H, takes the database to its schema; the release, and a build of
// dca20fcfa (the commit that added schema v141), put back
// by hand, each refuse the database and start nothing on it (plan,
// /var/lib/cloudfield: Downgrade).
func caseDowngradeAfterMove(t *testing.T, h *systemdHost, bin systemdBinaries) {
	if bin.base == "" {
		t.Skipf("set %s to an cloudfield-server built from dca20fcfa", systemdBaseEnv)
	}
	key := h.hostKey("/var/lib/cloudfield")
	h.putTree(bin)
	h.must("systemctl start cloudfield-server")
	h.waitServing("cloudfield-server")
	h.copyIn(bin.server, "/root/cloudfield-server.release")
	h.copyIn(bin.base, "/root/cloudfield-server.base")
	const refusals = "journalctl -u cloudfield-server -o cat | grep -cE 'store: database schema version [0-9]+ is newer than this binary supports'"
	for _, old := range []string{"release", "base"} {
		before := h.must(refusals + " || true")
		h.must("systemctl stop cloudfield-server\ncp /root/cloudfield-server." + old + " /usr/local/bin/cloudfield-server\nsystemctl reset-failed cloudfield-server")
		h.startFails("cloudfield-server", 1)
		h.waitShell(time.Minute, "the schema refusal of the "+old+" binary in the journal",
			fmt.Sprintf("test \"$(%s)\" -gt %s", refusals, before))
	}
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key after the downgrades is %s, want %s", got, key)
	}
}

// caseTreeLinksOldNames: on layout H with the old names gone, as a host
// whose real files and unit have only the Cloudfield names, the server
// built from this tree, started under systemd, links cloudfield-server, cloudfield
// and cloudfield-server.service to them and names the daemon-reload systemd
// needs before it loads the two unit names as one; after it, systemd runs
// the same unit and binary by either name. The release links only the
// Cloudfield names to the cloudfield ones.
func caseTreeLinksOldNames(t *testing.T, h *systemdHost, bin systemdBinaries) {
	h.putTree(bin)
	h.must(`rm /usr/local/bin/cloudfield-server /usr/local/bin/cloudfield /etc/systemd/system/cloudfield-server.service
systemctl daemon-reload
systemctl start cloudfield-server`)
	h.waitServing("cloudfield-server")
	h.requireLink("/usr/local/bin/cloudfield-server", "cloudfield-server")
	h.requireLink("/usr/local/bin/cloudfield", "cloudfield")
	h.requireLink("/etc/systemd/system/cloudfield-server.service", "cloudfield-server.service")
	h.waitShell(time.Minute, "the daemon-reload line in the journal",
		"journalctl -u cloudfield-server -o cat | grep -F 'systemd does not load cloudfield-server.service and cloudfield-server.service as one unit yet; it does after: sudo systemctl daemon-reload'")
	h.must("systemctl daemon-reload\nsystemctl restart cloudfield-server")
	h.waitServing("cloudfield-server")
	if got := h.unit("cloudfield-server", "Id"); got != "cloudfield-server.service" {
		t.Fatalf("Id through the old name = %q, want cloudfield-server.service", got)
	}
	if got := h.must("readlink /proc/$(systemctl show -p MainPID --value cloudfield-server)/exe"); got != "/usr/local/bin/cloudfield-server" {
		t.Fatalf("the unit runs %q through the old name, want /usr/local/bin/cloudfield-server", got)
	}
}

// caseSliceAlias: cloudfield.slice as a link to cloudfield.slice loads as a
// slice of its own, without cloudfield.slice's weights (trial S5).
func caseSliceAlias(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.must(`ln -s cloudfield.slice /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
systemd-run --unit trial-in-alias --slice cloudfield.slice sleep 600`)
	if got := h.unit("cloudfield.slice", "Id"); got != "cloudfield.slice" {
		t.Fatalf("Id of the linked slice = %q", got)
	}
	if got := h.unit("cloudfield.slice", "CPUWeight"); got != "50" {
		t.Fatalf("cloudfield.slice CPUWeight = %q, want 50", got)
	}
	if got := h.unit("cloudfield.slice", "CPUWeight"); got == "50" {
		t.Fatalf("the linked slice took cloudfield.slice's CPUWeight")
	}
	if got := h.unit("trial-in-alias", "ControlGroup"); got != "/cloudfield.slice/trial-in-alias.service" {
		t.Fatalf("a unit in the linked slice runs in %q", got)
	}
}

// caseUsermodBusyUser: usermod -l refuses a user a process runs as, and
// groupmod -n renames the group all the same, splitting the names (trial
// P1; cloudfield-omp with a broker running).
func caseUsermodBusyUser(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.must(`useradd --system --user-group --shell /usr/sbin/nologin trialomp
systemd-run --unit trial-broker --uid trialomp sleep 600
systemctl is-active -q trial-broker`)
	out := h.fails("usermod -l trialomp2 trialomp")
	if !strings.Contains(out, "usermod: user trialomp is currently used by process") {
		t.Fatalf("usermod on a busy user: %q", out)
	}
	h.must("groupmod -n trialomp2 trialomp")
	if got := h.must("id -gn trialomp"); got != "trialomp2" {
		t.Fatalf("the busy user's group is %q after groupmod", got)
	}
	h.must(`systemctl stop trial-broker
usermod -l trialomp2 trialomp`)
}

// caseRestoreArchive: backups of a host before and after it is moved by
// hand as the trial's f2.sh moves it (the unit with
// StateDirectory=cloudfield, data-dir /var/lib/cloudfield), restored by
// the commands people use today and by the plan's restore steps up to the
// copy-back line, on a plain directory and on a mount point (trial F2).
// The release has no migrate-names, so it serves whatever cloudfield.db names.
func caseRestoreArchive(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.linkClient()
	key := h.hostKey("/var/lib/cloudfield")
	h.must(`systemctl stop cloudfield-server
cd /
tar czf /root/pre-whole.tgz var/lib/cloudfield
args=
for p in ` + documentedBackupList + `; do
  if [ -e var/lib/cloudfield/$p ]; then args="$args var/lib/cloudfield/$p"; fi
done
tar czf /root/pre-list.tgz $args
mv /var/lib/cloudfield /var/lib/cloudfield
ln -s cloudfield /var/lib/cloudfield
mv /var/lib/cloudfield/cloudfield.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/cloudfield.db
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/cloudfield-server.service.d/statedir.conf
systemctl daemon-reload
cloudfield-server config set data-dir /var/lib/cloudfield >/dev/null
systemctl start cloudfield-server`)
	h.must("tar tvzf /root/pre-whole.tgz | grep -E '^d.* var/lib/cloudfield/$'")
	for _, a := range []string{"/root/pre-whole.tgz", "/root/pre-list.tgz"} {
		h.must("tar tvzf " + a + " | grep -E '^-.* var/lib/cloudfield/cloudfield\\.db$'")
	}
	h.fails("tar tzf /root/pre-list.tgz | grep -x 'var/lib/cloudfield/'")
	h.waitServing("cloudfield-server")
	if out, err := h.run("trial", "cloudfield workspace add after-move </dev/null"); err != nil {
		t.Fatalf("add a workspace after the move: %v\n%s", err, out)
	}
	h.must(`systemctl stop cloudfield-server
cp -a /var/lib/cloudfield /root/live-copy`)
	reset := func(h *systemdHost) {
		h.must(`systemctl stop cloudfield-server
rm -rf /var/lib/cloudfield.before-restore /var/lib/cloudfield
if [ -d /var/lib/cloudfield ] && [ ! -L /var/lib/cloudfield ]; then rm -rf /var/lib/cloudfield; fi
if [ ! -L /var/lib/cloudfield ]; then ln -s cloudfield /var/lib/cloudfield; fi
cp -a /root/live-copy /var/lib/cloudfield`)
	}
	// serves starts the server and requires the original key and, through
	// the pinned client, exactly the workspaces want of demo, after-move and
	// after-backup.
	serves := func(h *systemdHost, want ...string) {
		h.t.Helper()
		if _, err := h.sh(startAfterReset); err != nil {
			h.t.Fatalf("start: %v\n%s", err, h.must("journalctl -u cloudfield-server -n 20 -o cat"))
		}
		h.waitServing("cloudfield-server")
		if got := h.hostKey("/var/lib/cloudfield"); got != key {
			h.t.Fatalf("host key %s, want %s", got, key)
		}
		out, err := h.clientWorkspaces()
		if err != nil {
			h.t.Fatalf("the pinned client: %v\n%s", err, out)
		}
		for _, name := range []string{"demo", "after-move", "after-backup"} {
			if strings.Contains(out, name) != slices.Contains(want, name) {
				h.t.Fatalf("the server serves %q, want the workspaces %v", out, want)
			}
		}
	}
	const blockWholeDir = `mv /var/lib/cloudfield /var/lib/cloudfield.before-restore
tar xzf %s -C /
for d in ssh edge push slack; do if [ -d /var/lib/cloudfield.before-restore/$d ] && [ ! -e /var/lib/cloudfield/$d ]; then cp -a /var/lib/cloudfield.before-restore/$d /var/lib/cloudfield/; fi; done`
	const blockMount = `mkdir /var/lib/cloudfield/.before-restore
find /var/lib/cloudfield -mindepth 1 -maxdepth 1 ! -name .before-restore ! -name lost+found -exec mv -t /var/lib/cloudfield/.before-restore {} +
tar xzf %s -C /var/lib/cloudfield --strip-components=3
for d in ssh edge push slack; do if [ -d /var/lib/cloudfield/.before-restore/$d ] && [ ! -e /var/lib/cloudfield/$d ]; then cp -a /var/lib/cloudfield/.before-restore/$d /var/lib/cloudfield/; fi; done`

	t.Run("whole-plain", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must("tar xzf /root/pre-whole.tgz -C /")
		if h.must("stat -c %F /var/lib/cloudfield") != "directory" {
			t.Fatal("plain tar x kept the link")
		}
		serves(h, "demo", "after-move")
	})

	t.Run("whole-keep-directory-symlink", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must("tar xzf /root/pre-whole.tgz -C / --keep-directory-symlink")
		h.requireLink("/var/lib/cloudfield", "cloudfield")
		h.must("test -f /var/lib/cloudfield/cloudfield.db && test ! -L /var/lib/cloudfield/cloudfield.db && test -f /var/lib/cloudfield/cloudfield.db")
		serves(h, "demo")
	})

	t.Run("list-by-whole-directory-steps", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must("mv /var/lib/cloudfield /var/lib/cloudfield.before-restore")
		out, err := h.sh("tar xzf /root/pre-list.tgz -C /")
		var exit *exec.ExitError
		// GNU tar 1.35 (24.04) and 1.34 (22.04, Debian 12) word it apart.
		if !errors.As(err, &exit) || exit.ExitCode() != 2 ||
			!strings.Contains(out, "var/lib/cloudfield: Cannot mkdir: File exists") &&
				!strings.Contains(out, "Cannot open: No such file or directory") {
			t.Fatalf("a list archive over the dangling link: %v %q", err, out)
		}
		h.fails("test -e /var/lib/cloudfield/cloudfield.db")
	})

	t.Run("list-by-mount-block-plain", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must(fmt.Sprintf(blockMount, "/root/pre-list.tgz"))
		h.must("test -f /var/lib/cloudfield/cloudfield.db && test ! -L /var/lib/cloudfield/cloudfield.db && test ! -e /var/lib/cloudfield/cloudfield.db && test -d /var/lib/cloudfield/ssh")
		serves(h, "demo")
	})

	t.Run("post-move-backup-old-paths", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must(`cd /
tar czf /root/post-old-whole.tgz var/lib/cloudfield
args=
for p in ` + documentedBackupList + `; do
  if [ -e var/lib/cloudfield/$p ]; then args="$args var/lib/cloudfield/$p"; fi
done
tar czf /root/post-old-list.tgz $args`)
		out := h.must("tar tvzf /root/post-old-whole.tgz")
		if strings.Contains(out, "\n") || !strings.HasPrefix(out, "l") || !strings.HasSuffix(out, " var/lib/cloudfield -> cloudfield") {
			t.Fatalf("a whole backup by the old path holds %q, want only the link", out)
		}
		h.must("tar tvzf /root/post-old-list.tgz | grep -E '^l.* var/lib/cloudfield/cloudfield\\.db -> cloudfield\\.db$'")
		h.fails("tar tvzf /root/post-old-list.tgz | grep -E '^-.*\\.db$'")
	})

	t.Run("post-move-whole-by-whole-directory-steps", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must(`cd /
tar czf /root/post-new-whole.tgz var/lib/cloudfield`)
		h.must("tar tvzf /root/post-new-whole.tgz | grep -E '^-.* var/lib/cloudfield/cloudfield\\.db$'")
		h.must(startAfterReset)
		h.waitServing("cloudfield-server")
		if out, err := h.run("trial", "cloudfield workspace add after-backup </dev/null"); err != nil {
			t.Fatalf("add a workspace after the backup: %v\n%s", err, out)
		}
		h.must("systemctl stop cloudfield-server\n" + fmt.Sprintf(blockWholeDir, "/root/post-new-whole.tgz"))
		h.requireLink("/var/lib/cloudfield", "cloudfield")
		h.requireLink("/var/lib/cloudfield/cloudfield.db", "cloudfield.db")
		serves(h, "demo", "after-move")
	})

	// Trial F2: the release reads data-dir /var/lib/cloudfield, which the
	// steps left absent; migrate-names would move the restored tree there.
	t.Run("pre-move-whole-by-whole-directory-steps", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must(fmt.Sprintf(blockWholeDir, "/root/pre-whole.tgz"))
		if h.must("stat -c %F /var/lib/cloudfield") != "directory" {
			t.Fatal("the steps kept the /var/lib/cloudfield link")
		}
		h.fails("test -e /var/lib/cloudfield")
		if got := h.hostKey("/var/lib/cloudfield"); got != key {
			t.Fatalf("host key in the restored /var/lib/cloudfield is %s, want %s", got, key)
		}
		h.must(startAfterReset)
		h.waitServing("cloudfield-server")
		if got := h.hostKey("/var/lib/cloudfield"); got == key {
			t.Fatal("a start before migrate-names kept the original key; the case needs the new one")
		}
		out, err := h.clientWorkspaces()
		if err == nil || !strings.Contains(out, "key mismatch") {
			t.Fatalf("the pinned client on the new key: %v %q", err, out)
		}
	})

	t.Run("whole-by-mount-block-on-mount", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must(`mkdir /srv/disk
cp -a /var/lib/cloudfield/. /srv/disk/
rm -rf /var/lib/cloudfield
mkdir /var/lib/cloudfield
mount --bind /srv/disk /var/lib/cloudfield
findmnt -n /var/lib/cloudfield`)
		h.must(fmt.Sprintf(blockMount, "/root/pre-whole.tgz"))
		h.requireLink("/var/lib/cloudfield", "cloudfield")
		h.must("test -f /var/lib/cloudfield/cloudfield.db && test ! -L /var/lib/cloudfield/cloudfield.db && test -f /var/lib/cloudfield/.before-restore/cloudfield.db")
		serves(h, "demo")
		h.must(`systemctl stop cloudfield-server
umount /var/lib/cloudfield`)
	})
}

// documentedBackupList is v0.10.0's docs/install.md backup list, less
// checkouts/*.diffsnap/, which a host without sessions does not have.
const documentedBackupList = "cloudfield.db repos transcripts homes logins signing-keys linear profiles mirrors workspace-secrets"

// startAfterReset clears systemd's start rate limit, five starts in ten
// seconds, which cases that start the server again and again would hit,
// and NRestarts, which on 249 and 252 keeps the restarts of an earlier
// failed start through systemctl stop, so waitServing counts only this
// start's restarts.
const startAfterReset = "systemctl reset-failed cloudfield-server\nsystemctl start cloudfield-server"

// restartAfterReset, followed by a unit name, restarts it the same way.
const restartAfterReset = "systemctl reset-failed cloudfield-server\nsystemctl restart "

// caseUndoOriginalClient: the by-hand block for a data disk mounted at
// /var/lib/cloudfield with no fstab line, stopped after each line k, then a
// start that makes a new host key on the root disk, then the undo with a
// stop first: the original pinned client connects on the original key
// and reads its workspace (trial M3, M5; named case undo-original-client).
// A bind mount of /srv/disk stands in for the data disk.
func caseUndoOriginalClient(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.linkClient()
	h.must(`systemctl stop cloudfield-server
mkdir -p /srv/disk
cp -a /var/lib/cloudfield/. /srv/disk/
rm -rf /var/lib/cloudfield
mkdir /var/lib/cloudfield
mount --bind /srv/disk /var/lib/cloudfield
systemctl start cloudfield-server`)
	h.waitServing("cloudfield-server")
	key := h.hostKey("/var/lib/cloudfield")
	if _, err := h.clientWorkspaces(); err != nil {
		t.Fatalf("the client before the block: %v", err)
	}
	lines := []string{
		"systemctl stop cloudfield-server",
		"umount /var/lib/cloudfield",
		"mkdir /var/lib/cloudfield",
		"mount --bind /srv/disk /var/lib/cloudfield",
		"rmdir /var/lib/cloudfield",
	}
	for k := 2; k <= len(lines); k++ {
		t.Run(fmt.Sprintf("after-line-%d", k), func(t *testing.T) {
			h := h.in(t)
			h.must(strings.Join(lines[:k], "\n"))
			h.must(startAfterReset)
			h.waitServing("cloudfield-server")
			if got := h.hostKey("/var/lib/cloudfield"); got == key {
				t.Fatalf("a start after line %d kept the original key; the case needs the new one", k)
			}
			out, err := h.clientWorkspaces()
			if err == nil || !strings.Contains(out, "key mismatch") {
				t.Fatalf("the pinned client on the new key: %v %q", err, out)
			}
			h.must(`systemctl stop cloudfield-server
if [ -L /var/lib/cloudfield ]; then rm /var/lib/cloudfield; fi
if findmnt -n /var/lib/cloudfield >/dev/null; then umount /var/lib/cloudfield; fi
if [ -d /var/lib/cloudfield ]; then rmdir /var/lib/cloudfield; fi
mkdir -p /var/lib/cloudfield
mount --bind /srv/disk /var/lib/cloudfield
` + startAfterReset)
			h.waitServing("cloudfield-server")
			if got := h.hostKey("/var/lib/cloudfield"); got != key {
				t.Fatalf("host key after the undo is %s, want %s", got, key)
			}
			out, err = h.clientWorkspaces()
			if err != nil || !strings.Contains(out, "demo") {
				t.Fatalf("the original client after the undo: %v %q", err, out)
			}
			h.must(`systemctl stop cloudfield-server
umount /var/lib/cloudfield
rm -rf /var/lib/cloudfield
mkdir /var/lib/cloudfield
mount --bind /srv/disk /var/lib/cloudfield
` + startAfterReset)
			h.waitServing("cloudfield-server")
		})
	}
}

// casePlainDirNewStateDirectory: on a plain-directory host the unit with
// StateDirectory=cloudfield, as migrate-names' unit step writes it, started
// by systemd, makes an empty /var/lib/cloudfield, and the release serves
// from the real /var/lib/cloudfield with its key and rows, under systemd and in
// the foreground (the state of the plan's named case guard-foreground-serve).
func casePlainDirNewStateDirectory(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.linkClient()
	key := h.hostKey("/var/lib/cloudfield")
	check := func() {
		t.Helper()
		if got := h.must("stat -c %F /var/lib/cloudfield"); got != "directory" {
			t.Fatalf("/var/lib/cloudfield is a %s, want the real directory", got)
		}
		if got := h.hostKey("/var/lib/cloudfield"); got != key {
			t.Fatalf("host key %s, want %s", got, key)
		}
		if got := h.rows("/var/lib/cloudfield/cloudfield.db"); got != "1" {
			t.Fatalf("%s workspaces in /var/lib/cloudfield, want 1", got)
		}
		h.must("test -d /var/lib/cloudfield && test ! -L /var/lib/cloudfield && test -z \"$(ls -A /var/lib/cloudfield)\"")
	}
	h.must(`mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/cloudfield-server.service.d/statedir.conf
systemctl daemon-reload
systemctl restart cloudfield-server`)
	h.waitServing("cloudfield-server")
	check()
	h.must(`systemctl stop cloudfield-server
timeout 10 cloudfield-server serve --config /etc/cloudfield/server.conf >/root/serve.log 2>&1 && exit 1 || test $? = 124`)
	h.must("grep -F '(data dir /var/lib/cloudfield)' /root/serve.log")
	check()
}

// caseDowngradeByHand: the release before, put back by hand over the
// release's database, refuses it and starts nothing on it.
func caseDowngradeByHand(t *testing.T, h *systemdHost, bin systemdBinaries) {
	if bin.previous == "" {
		t.Skipf("set %s to the cloudfield-server of the release before", systemdPreviousEnv)
	}
	key := h.hostKey("/var/lib/cloudfield")
	h.copyIn(bin.previous, "/root/cloudfield-server.previous")
	h.must(`systemctl stop cloudfield-server
cp /root/cloudfield-server.previous /usr/local/bin/cloudfield-server`)
	h.startFails("cloudfield-server", 1)
	h.waitShell(time.Minute, "the schema refusal in the journal",
		"journalctl -u cloudfield-server -o cat | grep -E 'store: database schema version [0-9]+ is newer than this binary supports'")
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key after the downgrade is %s, want %s", got, key)
	}
}
