//go:build integration && linux

package server

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// A systemdCase is one case of the server host move (plan
// docs/plans/2026-12-03-names-under-the-hood.md, The server host; trial
// research/2026-12-03-names-under-the-hood/trials/results-01-systemd.md).
// A case with waits names the backlog row whose code it needs, or the
// machine it needs, and is skipped until then; the row that adds the code
// removes the skip and the case must fail before that code.
type systemdCase struct {
	name  string
	waits string
	run   func(t *testing.T, h *systemdHost, bin systemdBinaries)
}

var systemdCases = []systemdCase{
	{name: "statedirectory-through-link", run: caseStateDirectoryThroughLink},
	{name: "dropin-under-alias", run: caseDropInUnderAlias},
	{name: "layout-h", run: caseLayoutH},
	{name: "slice-alias", run: caseSliceAlias},
	{name: "usermod-busy-user", run: caseUsermodBusyUser},
	{name: "restore-archive", run: caseRestoreArchive},
	{name: "undo-original-client", run: caseUndoOriginalClient},
	{name: "guard-foreground-serve", run: caseGuardForegroundServe},
	{name: "downgrade-by-hand", run: caseDowngradeByHand},

	{name: "update-through-alias-released", run: caseUpdateThroughAliasReleased, waits: "SH-1, as its first step, before it writes any product code: it needs no new code, but a running updater in the container that fetches v0.9.0 and v0.10.0 from the network and leaves real .prev binaries (trial U1)"},
	{name: "close-by-hand-old-binary", run: caseCloseByHandOldBinary, waits: "SH-1: an aether-server whose updater's swap record names the real cloudfield.db on a moved host, as CLOUDFIELD_SYSTEMD_UPDATE_FROM; v0.10.0's names the aether.db link, so its closeByHand replaces the link with the snapshot"},
	{name: "vm-guest-restored", waits: "a machine: session VMs need /dev/kvm and `aether-server vm install` (trial V1, V3 with the guest's boot id or uptime saved outside the guest before it sleeps)"},
	{name: "sessions-through-link", waits: "a machine: session containers need the session image and Sysbox (trial D1)"},
	{name: "umount-under-live-session", waits: "a machine: a data disk and live sessions (trial M1)"},
	{name: "migrate-names-kill-each-step", waits: "SH-3: migrate-names killed after each step, rerun, --undo, rerun"},
	{name: "downgrade-after-move", waits: "SH-1: its schema step makes preflight and a binary put back by hand refuse a moved host"},
	{name: "guard-d-plain-dir", waits: "SH-3 and SH-1: migrate-names and guard (d)"},
	{name: "fstab-start-after-reload", waits: "SH-3 and SH-1: migrate-names' printed fstab block and the start guards"},
	{name: "bare-mount-start-before-mkdir", waits: "SH-3 and SH-1: migrate-names' printed bare-mount block and the start guards"},
	{name: "umount-held-not-vm", waits: "SH-3: migrate-names' printed text naming the holder by fuser"},
	{name: "omp-uid-pgrep", waits: "SH-3: migrate-names' rename of aether-omp"},
	{name: "omp-killed-after-usermod", waits: "SH-3: migrate-names' rename of aether-omp, killed between usermod and groupmod"},
	{name: "dropin-provenance", waits: "SH-3: a.conf only under aether-server.service.d, b.conf only under cloudfield-server.service.d, migrate-names killed mid-move, then --undo: each file in its own directory"},
	{name: "dropin-same-name-refused", waits: "SH-3: one file name under both aether-server.service.d and cloudfield-server.service.d; migrate-names refuses before the unit exchange and names both paths"},
	{name: "rerun-no-database", waits: "SH-3 and SH-1: migrate-names rerun on the empty root-disk directory"},
	{name: "restore-steps", waits: "SH-3 and SH-5: both restore blocks as the docs print them, run from a sudoer's non-root shell, through migrate-names, for pre- and post-move archives, whole and of only the documented list, on a plain directory and a mount point: the backup's database, same host key, edge enrolment and push key, stored paths under /var/lib/cloudfield"},
	{name: "restore-steps-against-live-dir", waits: "SH-3 and SH-5: a server restored by the steps compared with one restored over the live directory on v0.10.0 (invites/, assistant/, evidence/, connector/)"},
	{name: "restore-without-copy-back", waits: "SH-1 and SH-3: the steps without the copy-back line; guard (e) refuses while the set-aside directory holds a host key"},
	{name: "restore-plain-tar-refused", waits: "SH-1: guard (d) refuses a start after a pre-move archive restored with plain tar x, naming the fix"},
	{name: "restore-keep-symlink-refused", waits: "SH-1: guard (b) refuses a start after a pre-move archive restored with --keep-directory-symlink, naming the fix"},
	{name: "pre-move-archive-at-root-on-mount", waits: "SH-1: guard (d) names the root-disk case after a pre-move archive extracted at / on a mount-point host"},
	{name: "pre-move-backup-schema", waits: "SH-3: a v0.10.0 backup restored after the move; migrate-names applies the schema steps"},
	{name: "start-without-disk-before-undo", waits: "SH-1 and SH-3: files a start without the disk left under /var/lib/aether; a start before the undo refuses, the undo starts on the disk with the same key"},
	{name: "mount-unit-disk", waits: "a machine and SH-3: a mount-point data directory with a `.mount` unit, with `umount` run while sessions hold files on the disk, and a failure injected at each later by-hand line, each followed by the undo block (trial M4)"},
	{name: "update-staged-before-move", waits: "SH-3: an update staged just before migrate-names; it refuses after the stop"},
	{name: "self-link-new-name", waits: "SH-3: migrate-names with /var/lib/cloudfield a link to itself"},
	{name: "env-file-present-absent", waits: "SH-3: the move with aether-server.env present and absent"},
	{name: "rows-both-prefixes", waits: "SH-3: stored rows naming /var/lib/aether and /var/lib/cloudfield, read after the move"},
	{name: "old-install-after-move", waits: "SH-3: the release's aether-server install, scripts/install.sh --version and scripts/deploy-test.sh on a moved host"},
	{name: "update-and-trial-rollback-after-move", waits: "SH-1 and a release the container can fetch: --version downgrade to an SH-1 release, a failing trial restoring cloudfield.db.pre-update"},
	{name: "undo-fstab-each-line", waits: "a machine and SH-1: a data disk with an fstab line, umount while sessions hold files, the by-hand block stopped after each line; a start there serves the original disk and key (systemd mounts it again at /var/lib/aether, trial M2) or refuses, and never makes a new key; then the undo block: the disk back at /var/lib/aether with the same key, and the original pinned client reads its workspace (trial M1, M2)"},
	{name: "restart-probes-across-move", waits: "SH-3 and a machine: the restart acceptance probes across update, migrate-names, wake of a pre-move session and SIGKILL"},
	{name: "undo-after-reboot", waits: "a machine: a reboot at each by-hand line with the disk in fstab and without, then the undo (trial M5)"},
	{name: "vm-saved-before-move", waits: "a machine and SH-3: a VM saved before the move and woken after it from its snapshot; BindPaths names no /var/lib/aether, the guest's processes and memory survive (trial V2)"},
	{name: "vm-running-at-move", waits: "a machine and SH-3: a VM running at the move, saved and woken after it (trial V3)"},
	{name: "vm-cold-started", waits: "a machine and SH-3: a VM cold-started after the move; no unit names /var/lib/aether; relaunch of a pre-move session (trial V4)"},
	{name: "freeze-and-stats-after-move", waits: "a machine and SH-3: freeze and stats of a container and a VM made before the move"},
	{name: "omp-broker-vm-host", waits: "a machine and SH-3: a VM host with and without a running omp broker at the move"},
}

// TestIntegrationSystemdHostMove runs every case on every systemd version
// of the harness against a released server: CLOUDFIELD_SYSTEMD_FROM and
// CLOUDFIELD_SYSTEMD_CLIENT name its aether-server and aether binaries,
// CLOUDFIELD_SYSTEMD_PREVIOUS the aether-server of the release before.
func TestIntegrationSystemdHostMove(t *testing.T) {
	bin := systemdBinaries{
		server:   os.Getenv(systemdFromEnv),
		client:   os.Getenv(systemdClientEnv),
		previous: os.Getenv(systemdPreviousEnv),
	}
	if bin.server == "" || bin.client == "" {
		t.Skipf("set %s and %s to a released aether-server and aether", systemdFromEnv, systemdClientEnv)
	}
	if out, err := dockerOut("info", "--format", "{{.ServerVersion}}"); err != nil {
		t.Fatalf("%s and %s are set, but Docker does not answer: %v\n%s", systemdFromEnv, systemdClientEnv, err, out)
	}
	for _, rel := range systemdReleasesToRun(t) {
		t.Run(rel.base, func(t *testing.T) {
			image := buildSystemdImage(t, rel)
			for _, c := range systemdCases {
				t.Run(c.name, func(t *testing.T) {
					if c.waits != "" {
						t.Skip("waits for " + c.waits)
					}
					h := startSystemdHost(t, rel, image)
					h.installRelease(bin)
					c.run(t, h, bin)
				})
			}
		})
	}
}

// caseStateDirectoryThroughLink: the released unit says
// StateDirectory=aether. With /var/lib/aether a link, 249 and 252 refuse
// to start it and 255 follows the link; a dangling link never makes an
// empty directory; StateDirectory=cloudfield, PR 2's unit text, starts on
// every version (trial S1).
func caseStateDirectoryThroughLink(t *testing.T, h *systemdHost, _ systemdBinaries) {
	key := h.hostKey("/var/lib/aether")
	h.must(`systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether`)
	if h.systemd >= 255 {
		h.must("systemctl start aether-server")
		h.waitServing("aether-server")
	} else {
		h.startFails("aether-server", 238)
		h.waitShell(time.Minute, "the STATE_DIRECTORY failure in the journal", "journalctl -u aether-server -o cat | grep -F 'Failed at step STATE_DIRECTORY spawning /usr/local/bin/aether-server: Not a directory'")
	}
	h.requireLink("/var/lib/aether", "cloudfield")
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key after the link is %s, want %s", got, key)
	}

	h.must(`systemctl stop aether-server
mv /var/lib/cloudfield /var/lib/cloudfield.aside`)
	h.startFails("aether-server", 238)
	h.must("systemctl stop aether-server")
	h.fails("test -e /var/lib/cloudfield")
	h.requireLink("/var/lib/aether", "cloudfield")

	h.must(`mv /var/lib/cloudfield.aside /var/lib/cloudfield
mkdir -p /etc/systemd/system/aether-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/aether-server.service.d/statedir.conf
systemctl daemon-reload
systemctl start aether-server`)
	h.waitServing("aether-server")
	h.requireLink("/var/lib/aether", "cloudfield")
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key with StateDirectory=cloudfield is %s, want %s", got, key)
	}
}

// caseDropInUnderAlias: the release installs aether-server.service with
// cloudfield-server.service as a link to it. Of two drop-ins with one file
// name, the real name's is read; the journal is kept only under the real
// name (trial S3, S4).
func caseDropInUnderAlias(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.requireLink("/etc/systemd/system/cloudfield-server.service", "aether-server.service")
	h.must(`for n in aether cloudfield; do
  mkdir -p /etc/systemd/system/$n-server.service.d
  printf '%s\n' '[Service]' "Environment=TRIAL_DROPIN_$n=1" > /etc/systemd/system/$n-server.service.d/trial.conf
done
systemctl daemon-reload`)
	paths := h.unit("cloudfield-server", "DropInPaths")
	if paths != "/etc/systemd/system/aether-server.service.d/trial.conf" {
		t.Fatalf("DropInPaths through the alias = %q, want only the real name's drop-in", paths)
	}
	if got := h.unit("cloudfield-server", "Id"); got != "aether-server.service" {
		t.Fatalf("Id through the alias = %q", got)
	}
	if got := h.must("journalctl -u cloudfield-server --no-pager"); got != "-- No entries --" {
		t.Fatalf("journalctl -u cloudfield-server = %q, want no entries", got)
	}
	h.waitShell(time.Minute, "the startup in the journal", "journalctl -u aether-server -o cat | grep -F 'serving SSH on :2222'")
}

// caseLayoutH swaps the release's installed names by hand to layout H, the
// end state of the move with the release still running: the real unit
// cloudfield-server.service, aether-server.service its alias, the real
// files cloudfield-server and cloudfield, and the data directory and
// database under the new names with links at the old ones (trial S2, S3,
// S4 on layout H, layout-h.sh as corrected). Named case dropin-own-name:
// a drop-in under the alias's directory with a file name of its own, and
// one through a link at the old directory name, are both read, unlike
// trial S3's reading that the alias's directory is ignored; and the
// running server gets a drop-in's Environment= line from the alias's
// directory, not only systemd's listing of the file.
func caseLayoutH(t *testing.T, h *systemdHost, bin systemdBinaries) {
	key := h.hostKey("/var/lib/aether")
	h.must(layoutH + "\nsystemctl start aether-server")
	h.waitServing("cloudfield-server")
	if got := h.hostKey("/var/lib/aether"); got != key {
		t.Fatalf("host key on layout H is %s, want %s", got, key)
	}

	t.Run("unit-alias-calls", func(t *testing.T) {
		h := h.in(t)
		if got := h.unit("aether-server", "Id"); got != "cloudfield-server.service" {
			t.Fatalf("Id by the old name = %q, want cloudfield-server.service", got)
		}
		for _, name := range []string{"aether-server", "cloudfield-server"} {
			h.must(restartAfterReset + name)
			h.waitServing("cloudfield-server")
		}
		h.must("systemctl cat aether-server >/dev/null")
		out := h.fails("systemctl enable aether-server")
		if !strings.Contains(out, "Refusing to operate on alias name or linked unit file: aether-server.service") {
			t.Fatalf("enable by the old name: %q", out)
		}
		if got := h.must("readlink /proc/$(systemctl show -p MainPID --value aether-server)/exe"); got != "/usr/local/bin/cloudfield-server" {
			t.Fatalf("the unit runs %q, want /usr/local/bin/cloudfield-server", got)
		}
	})

	t.Run("journal-by-alias", func(t *testing.T) {
		h := h.in(t)
		h.must("pgrep -x cloudfield-serv")
		h.fails("pgrep -x aether-server")
		pid := "$(systemctl show -p MainPID --value cloudfield-server)"
		if got := h.must("ps -o comm= -p " + pid); got != "cloudfield-serv" {
			t.Fatalf("ps -o comm= shows %q, want cloudfield-serv", got)
		}
		if got := h.must("ps -o args= -p " + pid); !strings.HasPrefix(got, "/usr/local/bin/cloudfield-server serve ") {
			t.Fatalf("ps -o args= shows %q, want /usr/local/bin/cloudfield-server serve ...", got)
		}
		cursor := h.must("journalctl -n 1 --show-cursor -o cat | sed -n 's/^-- cursor: //p'")
		h.must(restartAfterReset + "aether-server")
		h.waitServing("cloudfield-server")
		after := "journalctl --after-cursor='" + cursor + "' -o cat "
		h.waitShell(time.Minute, "the startup in the journal under the real name", after+"-u cloudfield-server | grep -F 'serving SSH on :2222'")
		h.must(after + "_COMM=cloudfield-serv | grep -F 'serving SSH on :2222'")
		h.fails(after + "-u aether-server | grep -F 'serving SSH on :2222'")
	})

	t.Run("dropin-own-name", func(t *testing.T) {
		h := h.in(t)
		h.must(`mkdir -p /etc/systemd/system/aether-server.service.d
printf '%s\n' '[Service]' 'Environment=TRIAL_OWN=1' > /etc/systemd/system/aether-server.service.d/own.conf
systemctl daemon-reload`)
		if paths := h.unit("cloudfield-server", "DropInPaths"); !strings.Contains(paths, "/etc/systemd/system/aether-server.service.d/own.conf") {
			t.Fatalf("a drop-in under the alias with a name of its own is not read: %q", paths)
		}
		h.must(`rm -r /etc/systemd/system/aether-server.service.d
mkdir -p /etc/systemd/trial-linked
printf '%s\n' '[Service]' 'Environment=TRIAL_LINKED=1' > /etc/systemd/trial-linked/linked.conf
ln -s /etc/systemd/trial-linked /etc/systemd/system/aether-server.service.d
systemctl daemon-reload`)
		if paths := h.unit("cloudfield-server", "DropInPaths"); !strings.Contains(paths, "/etc/systemd/trial-linked/linked.conf") {
			t.Fatalf("a drop-in through a link at the old directory name is not read: %q", paths)
		}
	})

	t.Run("dropin-setting-takes-effect", func(t *testing.T) {
		h := h.in(t)
		h.must(`rm -rf /etc/systemd/system/aether-server.service.d
mkdir /etc/systemd/system/aether-server.service.d
printf '%s\n' '[Service]' 'Environment=TRIAL_SETTING=from-alias-dir' > /etc/systemd/system/aether-server.service.d/operator.conf
systemctl daemon-reload
` + restartAfterReset + "aether-server")
		h.waitServing("cloudfield-server")
		h.must("tr '\\0' '\\n' </proc/$(systemctl show -p MainPID --value cloudfield-server)/environ | grep -x TRIAL_SETTING=from-alias-dir")
	})

	// Trial U2: an update through the alias leaves the release before as
	// .prev under the real names; the documented manual rollback names the
	// old ones.
	t.Run("old-manual-rollback", func(t *testing.T) {
		if bin.previous == "" {
			t.Skipf("set %s to the aether-server of the release before", systemdPreviousEnv)
		}
		h := h.in(t)
		h.copyIn(bin.previous, "/usr/local/bin/cloudfield-server.prev")
		h.must(`cp /usr/local/bin/cloudfield /usr/local/bin/cloudfield.prev
systemctl stop aether-server`)
		out := h.fails("mv /usr/local/bin/aether-server.prev /usr/local/bin/aether-server")
		if !strings.Contains(out, "cannot stat '/usr/local/bin/aether-server.prev'") {
			t.Fatalf("the documented rollback on layout H: %q", out)
		}
		h.requireLink("/usr/local/bin/aether-server", "cloudfield-server")
		h.must(`mv /usr/local/bin/cloudfield-server.prev /usr/local/bin/aether-server.prev
mv /usr/local/bin/cloudfield.prev /usr/local/bin/aether.prev
mv /usr/local/bin/aether-server.prev /usr/local/bin/aether-server
mv /usr/local/bin/aether.prev /usr/local/bin/aether
` + startAfterReset)
		h.waitServing("cloudfield-server")
		h.must("test ! -L /usr/local/bin/aether-server")
		if got := h.must("readlink /proc/$(systemctl show -p MainPID --value aether-server)/exe"); got != "/usr/local/bin/cloudfield-server" {
			t.Fatalf("after the rollback the unit runs %q, want the release's /usr/local/bin/cloudfield-server", got)
		}
		h.copyIn(bin.previous, "/root/aether-server.previous")
		h.must("cmp /usr/local/bin/aether-server /root/aether-server.previous")
	})
}

// layoutH swaps an installed release's names by hand, the server stopped
// and not started again (trial layout-h.sh as corrected, layout-h-u.sh).
const layoutH = `systemctl stop aether-server
systemctl disable aether-server
rm -f /etc/systemd/system/cloudfield-server.service
mv /etc/systemd/system/aether-server.service /etc/systemd/system/cloudfield-server.service
ln -s cloudfield-server.service /etc/systemd/system/aether-server.service
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'ExecStart=' 'ExecStart=/usr/local/bin/cloudfield-server serve --config /etc/aether/server.conf' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/cloudfield-server.service.d/execstart.conf
rm -f /usr/local/bin/cloudfield-server
mv /usr/local/bin/aether-server /usr/local/bin/cloudfield-server
ln -s cloudfield-server /usr/local/bin/aether-server
rm -f /usr/local/bin/cloudfield
mv /usr/local/bin/aether /usr/local/bin/cloudfield
ln -s cloudfield /usr/local/bin/aether
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
mv /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/aether.db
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
		t.Skipf("set %s to v0.9.0's aether-server", systemdPreviousEnv)
	}
	h.copyIn(bin.server, "/root/aether-server.release")
	h.copyIn(bin.previous, "/root/aether-server.previous")
	h.must(`systemctl disable --now aether-server
rm -f /usr/local/bin/aether /usr/local/bin/aether-server /usr/local/bin/cloudfield /usr/local/bin/cloudfield-server
rm -f /etc/systemd/system/aether-server.service /etc/systemd/system/cloudfield-server.service
rm -rf /etc/aether /var/lib/aether
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/v0.9.0/scripts/install.sh | sh -s -- --version v0.9.0 --role none
aether-server install >/dev/null
echo AETHER_NO_UPDATE_CHECK=1 > /etc/aether/aether-server.env
systemctl daemon-reload
systemctl enable --now aether-server`)
	h.waitServing("aether-server")
	h.must("cmp /usr/local/bin/aether-server /root/aether-server.previous")
	h.linkClient()
	key := h.hostKey("/var/lib/aether")
	h.must(layoutH + "\ncloudfield-server config set data-dir /var/lib/cloudfield >/dev/null\ncp /usr/local/bin/cloudfield /root/aether.previous\nsystemctl start aether-server")
	h.waitServing("cloudfield-server")
	h.copyIn(bin.client, "/root/aether.release")

	h.must("cloudfield-server update --version v0.10.0")
	h.waitServing("cloudfield-server")
	h.requireLink("/usr/local/bin/aether-server", "cloudfield-server")
	h.requireLink("/usr/local/bin/aether", "cloudfield")
	h.requireLink("/var/lib/cloudfield/aether.db", "cloudfield.db")
	h.must(`cmp /usr/local/bin/cloudfield-server /root/aether-server.release
cmp /usr/local/bin/cloudfield-server.prev /root/aether-server.previous
cmp /usr/local/bin/cloudfield /root/aether.release
cmp /usr/local/bin/cloudfield.prev /root/aether.previous
test ! -L /usr/local/bin/cloudfield-server.prev
test ! -L /usr/local/bin/cloudfield.prev
test ! -e /usr/local/bin/aether-server.prev
test ! -e /usr/local/bin/aether.prev`)
	if got := h.must("readlink /proc/$(systemctl show -p MainPID --value aether-server)/exe"); got != "/usr/local/bin/cloudfield-server" {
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

// caseCloseByHandOldBinary: CLOUDFIELD_SYSTEMD_UPDATE_FROM, an
// aether-server with SH-1's swap record, replaces the installed release; on
// layout H its own updater updates to CLOUDFIELD_SYSTEMD_UPDATE_TO, a later
// release with a schema step, and writes the record. The record is set back
// to verifying with a snapshot taken before the update, the state of a trial
// the new binary has not committed, and UPDATE_FROM is put back by hand by
// the new manual rollback line. Its closeByHand must restore the snapshot
// onto the real cloudfield.db and leave aether.db a link (plan, aether.db:
// Tests). With v0.10.0 as UPDATE_FROM the record names the aether.db link,
// which closeByHand replaces, and the case fails.
func caseCloseByHandOldBinary(t *testing.T, h *systemdHost, _ systemdBinaries) {
	from, to := os.Getenv(systemdUpdateFromEnv), os.Getenv(systemdUpdateToEnv)
	if from == "" || to == "" {
		t.Skipf("set %s to an aether-server with SH-1's swap record and %s to a later release with a schema step", systemdUpdateFromEnv, systemdUpdateToEnv)
	}
	h.copyIn(from, "/root/aether-server.release")
	h.linkClient()
	key := h.hostKey("/var/lib/aether")
	h.must(`systemctl stop aether-server
cp /root/aether-server.release /usr/local/bin/aether-server
` + layoutH + "\ncloudfield-server config set data-dir /var/lib/cloudfield >/dev/null\nsystemctl start aether-server")
	h.waitServing("cloudfield-server")
	h.must(`systemctl stop aether-server
sqlite3 /var/lib/cloudfield/cloudfield.db '.backup /root/before-update.db'
systemctl start aether-server`)
	h.waitServing("cloudfield-server")

	h.must("cloudfield-server update --version " + to)
	h.waitServing("cloudfield-server")
	if out, err := h.run("trial", "cloudfield workspace add after-update </dev/null"); err != nil {
		t.Fatalf("add a workspace after the update: %v\n%s", err, out)
	}
	const record = "/var/lib/cloudfield/server-update/swap.json"
	h.must(`grep -q '"phase":"applied"' ` + record + ` && grep -q '"database":"' ` + record + ` && grep -q '"schema_before":' ` + record)
	h.must(`systemctl stop aether-server
cp /root/before-update.db /var/lib/cloudfield/server-update/cloudfield.db.pre-update
sed -i -e 's/"phase":"applied"/"phase":"verifying"/' -e 's/"recorded":true/"recorded":false/' -e 's#"schema_before":#"snapshot":"/var/lib/cloudfield/server-update/cloudfield.db.pre-update","schema_before":#' ` + record + `
mv /usr/local/bin/cloudfield-server.prev /usr/local/bin/cloudfield-server
` + startAfterReset)
	h.waitServing("cloudfield-server")
	h.must("cmp /usr/local/bin/cloudfield-server /root/aether-server.release")
	h.must(`grep -q '"phase":"rolled_back"' ` + record + ` && grep -q 'started instead of' ` + record)
	h.requireLink("/var/lib/aether", "cloudfield")
	h.requireLink("/var/lib/cloudfield/aether.db", "cloudfield.db")
	h.must("test -f /var/lib/cloudfield/cloudfield.db && test ! -L /var/lib/cloudfield/cloudfield.db && test ! -e /var/lib/cloudfield/server-update/cloudfield.db.pre-update")
	if got := h.rows("/var/lib/cloudfield/cloudfield.db"); got != "1" {
		t.Fatalf("%s workspaces after the rollback by hand, want the snapshot's 1", got)
	}
	if got := h.hostKey("/var/lib/cloudfield"); got != key {
		t.Fatalf("host key after the rollback by hand is %s, want %s", got, key)
	}
}

// caseSliceAlias: cloudfield.slice as a link to aether.slice loads as a
// slice of its own, without aether.slice's weights (trial S5).
func caseSliceAlias(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.must(`ln -s aether.slice /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
systemd-run --unit trial-in-alias --slice cloudfield.slice sleep 600`)
	if got := h.unit("cloudfield.slice", "Id"); got != "cloudfield.slice" {
		t.Fatalf("Id of the linked slice = %q", got)
	}
	if got := h.unit("aether.slice", "CPUWeight"); got != "50" {
		t.Fatalf("aether.slice CPUWeight = %q, want 50", got)
	}
	if got := h.unit("cloudfield.slice", "CPUWeight"); got == "50" {
		t.Fatalf("the linked slice took aether.slice's CPUWeight")
	}
	if got := h.unit("trial-in-alias", "ControlGroup"); got != "/cloudfield.slice/trial-in-alias.service" {
		t.Fatalf("a unit in the linked slice runs in %q", got)
	}
}

// caseUsermodBusyUser: usermod -l refuses a user a process runs as, and
// groupmod -n renames the group all the same, splitting the names (trial
// P1; aether-omp with a broker running).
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
// The release has no migrate-names, so it serves whatever aether.db names.
func caseRestoreArchive(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.linkClient()
	key := h.hostKey("/var/lib/aether")
	h.must(`systemctl stop aether-server
cd /
tar czf /root/pre-whole.tgz var/lib/aether
args=
for p in ` + documentedBackupList + `; do
  if [ -e var/lib/aether/$p ]; then args="$args var/lib/aether/$p"; fi
done
tar czf /root/pre-list.tgz $args
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
mv /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/aether.db
mkdir -p /etc/systemd/system/aether-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/aether-server.service.d/statedir.conf
systemctl daemon-reload
aether-server config set data-dir /var/lib/cloudfield >/dev/null
systemctl start aether-server`)
	h.must("tar tvzf /root/pre-whole.tgz | grep -E '^d.* var/lib/aether/$'")
	for _, a := range []string{"/root/pre-whole.tgz", "/root/pre-list.tgz"} {
		h.must("tar tvzf " + a + " | grep -E '^-.* var/lib/aether/aether\\.db$'")
	}
	h.fails("tar tzf /root/pre-list.tgz | grep -x 'var/lib/aether/'")
	h.waitServing("aether-server")
	if out, err := h.run("trial", "cloudfield workspace add after-move </dev/null"); err != nil {
		t.Fatalf("add a workspace after the move: %v\n%s", err, out)
	}
	h.must(`systemctl stop aether-server
cp -a /var/lib/cloudfield /root/live-copy`)
	reset := func(h *systemdHost) {
		h.must(`systemctl stop aether-server
rm -rf /var/lib/cloudfield.before-restore /var/lib/cloudfield
if [ -d /var/lib/aether ] && [ ! -L /var/lib/aether ]; then rm -rf /var/lib/aether; fi
if [ ! -L /var/lib/aether ]; then ln -s cloudfield /var/lib/aether; fi
cp -a /root/live-copy /var/lib/cloudfield`)
	}
	// serves starts the server and requires the original key and, through
	// the pinned client, exactly the workspaces want of demo, after-move and
	// after-backup.
	serves := func(h *systemdHost, want ...string) {
		h.t.Helper()
		if _, err := h.sh(startAfterReset); err != nil {
			h.t.Fatalf("start: %v\n%s", err, h.must("journalctl -u aether-server -n 20 -o cat"))
		}
		h.waitServing("aether-server")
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
for d in ssh edge push slack; do if [ -d /var/lib/cloudfield.before-restore/$d ] && [ ! -e /var/lib/aether/$d ]; then cp -a /var/lib/cloudfield.before-restore/$d /var/lib/aether/; fi; done`
	const blockMount = `mkdir /var/lib/cloudfield/.before-restore
find /var/lib/cloudfield -mindepth 1 -maxdepth 1 ! -name .before-restore ! -name lost+found -exec mv -t /var/lib/cloudfield/.before-restore {} +
tar xzf %s -C /var/lib/cloudfield --strip-components=3
for d in ssh edge push slack; do if [ -d /var/lib/cloudfield/.before-restore/$d ] && [ ! -e /var/lib/cloudfield/$d ]; then cp -a /var/lib/cloudfield/.before-restore/$d /var/lib/cloudfield/; fi; done`

	t.Run("whole-plain", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must("tar xzf /root/pre-whole.tgz -C /")
		if h.must("stat -c %F /var/lib/aether") != "directory" {
			t.Fatal("plain tar x kept the link")
		}
		serves(h, "demo", "after-move")
	})

	t.Run("whole-keep-directory-symlink", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must("tar xzf /root/pre-whole.tgz -C / --keep-directory-symlink")
		h.requireLink("/var/lib/aether", "cloudfield")
		h.must("test -f /var/lib/cloudfield/aether.db && test ! -L /var/lib/cloudfield/aether.db && test -f /var/lib/cloudfield/cloudfield.db")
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
			!strings.Contains(out, "var/lib/aether: Cannot mkdir: File exists") &&
				!strings.Contains(out, "Cannot open: No such file or directory") {
			t.Fatalf("a list archive over the dangling link: %v %q", err, out)
		}
		h.fails("test -e /var/lib/aether/aether.db")
	})

	t.Run("list-by-mount-block-plain", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must(fmt.Sprintf(blockMount, "/root/pre-list.tgz"))
		h.must("test -f /var/lib/cloudfield/aether.db && test ! -L /var/lib/cloudfield/aether.db && test ! -e /var/lib/cloudfield/cloudfield.db && test -d /var/lib/cloudfield/ssh")
		serves(h, "demo")
	})

	t.Run("post-move-backup-old-paths", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must(`cd /
tar czf /root/post-old-whole.tgz var/lib/aether
args=
for p in ` + documentedBackupList + `; do
  if [ -e var/lib/aether/$p ]; then args="$args var/lib/aether/$p"; fi
done
tar czf /root/post-old-list.tgz $args`)
		out := h.must("tar tvzf /root/post-old-whole.tgz")
		if strings.Contains(out, "\n") || !strings.HasPrefix(out, "l") || !strings.HasSuffix(out, " var/lib/aether -> cloudfield") {
			t.Fatalf("a whole backup by the old path holds %q, want only the link", out)
		}
		h.must("tar tvzf /root/post-old-list.tgz | grep -E '^l.* var/lib/aether/aether\\.db -> cloudfield\\.db$'")
		h.fails("tar tvzf /root/post-old-list.tgz | grep -E '^-.*\\.db$'")
	})

	t.Run("post-move-whole-by-whole-directory-steps", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must(`cd /
tar czf /root/post-new-whole.tgz var/lib/cloudfield`)
		h.must("tar tvzf /root/post-new-whole.tgz | grep -E '^-.* var/lib/cloudfield/cloudfield\\.db$'")
		h.must(startAfterReset)
		h.waitServing("aether-server")
		if out, err := h.run("trial", "cloudfield workspace add after-backup </dev/null"); err != nil {
			t.Fatalf("add a workspace after the backup: %v\n%s", err, out)
		}
		h.must("systemctl stop aether-server\n" + fmt.Sprintf(blockWholeDir, "/root/post-new-whole.tgz"))
		h.requireLink("/var/lib/aether", "cloudfield")
		h.requireLink("/var/lib/cloudfield/aether.db", "cloudfield.db")
		serves(h, "demo", "after-move")
	})

	// Trial F2: the release reads data-dir /var/lib/cloudfield, which the
	// steps left absent; migrate-names would move the restored tree there.
	t.Run("pre-move-whole-by-whole-directory-steps", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must(fmt.Sprintf(blockWholeDir, "/root/pre-whole.tgz"))
		if h.must("stat -c %F /var/lib/aether") != "directory" {
			t.Fatal("the steps kept the /var/lib/aether link")
		}
		h.fails("test -e /var/lib/cloudfield")
		if got := h.hostKey("/var/lib/aether"); got != key {
			t.Fatalf("host key in the restored /var/lib/aether is %s, want %s", got, key)
		}
		h.must(startAfterReset)
		h.waitServing("aether-server")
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
		h.requireLink("/var/lib/aether", "cloudfield")
		h.must("test -f /var/lib/cloudfield/aether.db && test ! -L /var/lib/cloudfield/aether.db && test -f /var/lib/cloudfield/.before-restore/cloudfield.db")
		serves(h, "demo")
		h.must(`systemctl stop aether-server
umount /var/lib/cloudfield`)
	})
}

// documentedBackupList is v0.10.0's docs/install.md backup list, less
// checkouts/*.diffsnap/, which a host without sessions does not have.
const documentedBackupList = "aether.db repos transcripts homes logins signing-keys linear profiles mirrors workspace-secrets"

// startAfterReset clears systemd's start rate limit, five starts in ten
// seconds, which cases that start the server again and again would hit.
const startAfterReset = "systemctl reset-failed aether-server\nsystemctl start aether-server"

// restartAfterReset, followed by a unit name, restarts it the same way.
const restartAfterReset = "systemctl reset-failed aether-server\nsystemctl restart "

// caseUndoOriginalClient: the by-hand block for a data disk mounted at
// /var/lib/aether with no fstab line, stopped after each line k, then a
// start that makes a new host key on the root disk, then the undo with a
// stop first: the original pinned client connects on the original key
// and reads its workspace (trial M3, M5; named case undo-original-client).
// A bind mount of /srv/disk stands in for the data disk.
func caseUndoOriginalClient(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.linkClient()
	h.must(`systemctl stop aether-server
mkdir -p /srv/disk
cp -a /var/lib/aether/. /srv/disk/
rm -rf /var/lib/aether
mkdir /var/lib/aether
mount --bind /srv/disk /var/lib/aether
systemctl start aether-server`)
	h.waitServing("aether-server")
	key := h.hostKey("/var/lib/aether")
	if _, err := h.clientWorkspaces(); err != nil {
		t.Fatalf("the client before the block: %v", err)
	}
	lines := []string{
		"systemctl stop aether-server",
		"umount /var/lib/aether",
		"mkdir /var/lib/cloudfield",
		"mount --bind /srv/disk /var/lib/cloudfield",
		"rmdir /var/lib/aether",
	}
	for k := 2; k <= len(lines); k++ {
		t.Run(fmt.Sprintf("after-line-%d", k), func(t *testing.T) {
			h := h.in(t)
			h.must(strings.Join(lines[:k], "\n"))
			h.must(startAfterReset)
			h.waitServing("aether-server")
			if got := h.hostKey("/var/lib/aether"); got == key {
				t.Fatalf("a start after line %d kept the original key; the case needs the new one", k)
			}
			out, err := h.clientWorkspaces()
			if err == nil || !strings.Contains(out, "key mismatch") {
				t.Fatalf("the pinned client on the new key: %v %q", err, out)
			}
			h.must(`systemctl stop aether-server
if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
if findmnt -n /var/lib/cloudfield >/dev/null; then umount /var/lib/cloudfield; fi
if [ -d /var/lib/cloudfield ]; then rmdir /var/lib/cloudfield; fi
mkdir -p /var/lib/aether
mount --bind /srv/disk /var/lib/aether
` + startAfterReset)
			h.waitServing("aether-server")
			if got := h.hostKey("/var/lib/aether"); got != key {
				t.Fatalf("host key after the undo is %s, want %s", got, key)
			}
			out, err = h.clientWorkspaces()
			if err != nil || !strings.Contains(out, "demo") {
				t.Fatalf("the original client after the undo: %v %q", err, out)
			}
			h.must(`systemctl stop aether-server
umount /var/lib/aether
rm -rf /var/lib/aether
mkdir /var/lib/aether
mount --bind /srv/disk /var/lib/aether
` + startAfterReset)
			h.waitServing("aether-server")
		})
	}
}

// caseGuardForegroundServe holds the guard case: a plain-directory host's
// real /var/lib/aether is never moved aside. The state it needs runs now:
// the unit with StateDirectory=cloudfield, as migrate-names' unit step
// writes it, started by systemd, makes an empty /var/lib/cloudfield, and
// the release then serves from the real /var/lib/aether, under systemd and
// in the foreground. What a start refuses there is SH-1's guard (d) on
// SH-3's half-moved state.
func caseGuardForegroundServe(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.linkClient()
	key := h.hostKey("/var/lib/aether")
	check := func() {
		t.Helper()
		if got := h.must("stat -c %F /var/lib/aether"); got != "directory" {
			t.Fatalf("/var/lib/aether is a %s, want the real directory", got)
		}
		if got := h.hostKey("/var/lib/aether"); got != key {
			t.Fatalf("host key %s, want %s", got, key)
		}
		if got := h.rows("/var/lib/aether/aether.db"); got != "1" {
			t.Fatalf("%s workspaces in /var/lib/aether, want 1", got)
		}
		h.must("test -d /var/lib/cloudfield && test ! -L /var/lib/cloudfield && test -z \"$(ls -A /var/lib/cloudfield)\"")
	}
	h.must(`mkdir -p /etc/systemd/system/aether-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/aether-server.service.d/statedir.conf
systemctl daemon-reload
systemctl restart aether-server`)
	h.waitServing("aether-server")
	check()
	h.must(`systemctl stop aether-server
timeout 10 aether-server serve --config /etc/aether/server.conf >/root/serve.log 2>&1 && exit 1 || test $? = 124`)
	h.must("grep -F '(data dir /var/lib/aether)' /root/serve.log")
	check()
	t.Run("refusal", func(t *testing.T) {
		t.Skip("waits for SH-1's guard (d) and SH-3's migrate-names: no refusal names a step that moves the real /var/lib/aether aside or mounts a disk that does not exist")
	})
}

// caseDowngradeByHand: the release before, put back by hand over the
// release's database, refuses it and starts nothing on it.
func caseDowngradeByHand(t *testing.T, h *systemdHost, bin systemdBinaries) {
	if bin.previous == "" {
		t.Skipf("set %s to the aether-server of the release before", systemdPreviousEnv)
	}
	key := h.hostKey("/var/lib/aether")
	h.copyIn(bin.previous, "/root/aether-server.previous")
	h.must(`systemctl stop aether-server
cp /root/aether-server.previous /usr/local/bin/aether-server`)
	h.startFails("aether-server", 1)
	h.must("journalctl -u aether-server -o cat | grep -E 'store: database schema version [0-9]+ is newer than this binary supports'")
	if got := h.hostKey("/var/lib/aether"); got != key {
		t.Fatalf("host key after the downgrade is %s, want %s", got, key)
	}
}
