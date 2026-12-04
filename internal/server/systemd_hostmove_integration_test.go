//go:build integration && linux

package server

import (
	"fmt"
	"os"
	"strings"
	"testing"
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
	{name: "restore-pre-move-archive", run: caseRestorePreMoveArchive},
	{name: "undo-original-client", run: caseUndoOriginalClient},
	{name: "guard-foreground-serve", run: caseGuardForegroundServe},
	{name: "downgrade-by-hand", run: caseDowngradeByHand},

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
	{name: "dropin-provenance", waits: "SH-3: migrate-names' drop-in move and --undo"},
	{name: "rerun-no-database", waits: "SH-3 and SH-1: migrate-names rerun on the empty root-disk directory"},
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
	requireDockerDaemon(t)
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
		h.must("journalctl -u aether-server -o cat | grep -F 'Failed at step STATE_DIRECTORY spawning /usr/local/bin/aether-server: Not a directory'")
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
	h.must("journalctl -u aether-server -o cat | grep -F 'serving SSH on :2222'")
}

// caseLayoutH swaps the release's installed names by hand to layout H, the
// end state of the move with the release still running: the real unit
// cloudfield-server.service, aether-server.service its alias, the real
// files cloudfield-server and cloudfield, and the data directory and
// database under the new names with links at the old ones (trial S2, S3,
// S4 on layout H, layout-h.sh as corrected). Named case dropin-own-name:
// a drop-in under the alias's directory with a file name of its own, and
// one through a link at the old directory name, are both read, unlike
// trial S3's reading that the alias's directory is ignored.
func caseLayoutH(t *testing.T, h *systemdHost, _ systemdBinaries) {
	key := h.hostKey("/var/lib/aether")
	h.must(`systemctl stop aether-server
systemctl disable aether-server
rm -f /etc/systemd/system/cloudfield-server.service
mv /etc/systemd/system/aether-server.service /etc/systemd/system/cloudfield-server.service
ln -s cloudfield-server.service /etc/systemd/system/aether-server.service
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'ExecStart=' 'ExecStart=/usr/local/bin/cloudfield-server serve --config /etc/aether/server.conf' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/cloudfield-server.service.d/execstart.conf
rm /usr/local/bin/cloudfield-server
mv /usr/local/bin/aether-server /usr/local/bin/cloudfield-server
ln -s cloudfield-server /usr/local/bin/aether-server
rm /usr/local/bin/cloudfield
mv /usr/local/bin/aether /usr/local/bin/cloudfield
ln -s cloudfield /usr/local/bin/aether
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
mv /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/aether.db
systemctl daemon-reload
systemctl enable cloudfield-server
systemctl start aether-server`)
	h.waitServing("cloudfield-server")
	if got := h.hostKey("/var/lib/aether"); got != key {
		t.Fatalf("host key on layout H is %s, want %s", got, key)
	}

	t.Run("unit-alias-calls", func(t *testing.T) {
		h := h.in(t)
		if got := h.unit("aether-server", "Id"); got != "cloudfield-server.service" {
			t.Fatalf("Id by the old name = %q, want cloudfield-server.service", got)
		}
		h.must("systemctl restart aether-server")
		h.waitServing("cloudfield-server")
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
		h.must("journalctl _COMM=cloudfield-serv -o cat | grep -F 'serving SSH on :2222'")
		h.must("journalctl -u cloudfield-server -o cat | grep -F 'serving SSH on :2222'")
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

// caseRestorePreMoveArchive: backups taken before the move, restored on a
// host moved by hand as the trial's f2.sh moves it (the unit with
// StateDirectory=cloudfield, data-dir /var/lib/cloudfield), by the
// commands people use today and by the plan's restore steps (trial F2).
func caseRestorePreMoveArchive(t *testing.T, h *systemdHost, _ systemdBinaries) {
	h.linkClient()
	key := h.hostKey("/var/lib/aether")
	h.must(`systemctl stop aether-server
cd /
tar czf /root/pre-whole.tgz var/lib/aether
args=
for p in aether.db repos transcripts homes logins signing-keys linear profiles mirrors workspace-secrets; do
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

	t.Run("whole-plain", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must("tar xzf /root/pre-whole.tgz -C /")
		if h.must("stat -c %F /var/lib/aether") != "directory" {
			t.Fatal("plain tar x kept the link")
		}
		h.must("systemctl start aether-server")
		h.waitServing("aether-server")
		if got := h.rows("/var/lib/cloudfield/aether.db"); got != "2" {
			t.Fatalf("the server reads %s workspaces, want the live 2: the backup is beside it, not read", got)
		}
	})

	t.Run("whole-keep-directory-symlink", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		h.must("tar xzf /root/pre-whole.tgz -C / --keep-directory-symlink")
		h.requireLink("/var/lib/aether", "cloudfield")
		h.must("test -f /var/lib/cloudfield/aether.db && test ! -L /var/lib/cloudfield/aether.db && test -f /var/lib/cloudfield/cloudfield.db")
		h.must("systemctl start aether-server")
		h.waitServing("aether-server")
		if got := h.rows("/var/lib/cloudfield/aether.db"); got != "1" {
			t.Fatalf("the server reads %s workspaces, want the backup's 1", got)
		}
		if got := h.hostKey("/var/lib/cloudfield"); got != key {
			t.Fatalf("host key %s, want %s", got, key)
		}
		if _, err := h.clientWorkspaces(); err != nil {
			t.Fatalf("the pinned client: %v", err)
		}
	})

	t.Run("list-by-whole-directory-steps", func(t *testing.T) {
		h := h.in(t)
		reset(h)
		// GNU tar 1.35 (24.04) says "var/lib/aether: Cannot mkdir: File
		// exists", 1.34 (22.04, Debian 12) "Cannot open: No such file or
		// directory" for each member; both exit 2 and restore nothing.
		out := h.must(`mv /var/lib/cloudfield /var/lib/cloudfield.before-restore
tar xzf /root/pre-list.tgz -C / 2>/dev/null; echo "tar exit $?"`)
		if out != "tar exit 2" {
			t.Fatalf("a list archive over the dangling link: %q", out)
		}
		h.fails("test -e /var/lib/aether/aether.db")
	})
}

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
	// Each line k starts the server three times; the reset keeps systemd's
	// start rate limit, five starts in ten seconds, out of the case.
	const start = "systemctl reset-failed aether-server\nsystemctl start aether-server"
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
			h.must(start)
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
` + start)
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
` + start)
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
		h.must("test -z \"$(ls -A /var/lib/cloudfield)\"")
	}
	h.must(`mkdir -p /etc/systemd/system/aether-server.service.d
printf '%s\n' '[Service]' 'StateDirectory=' 'StateDirectory=cloudfield' > /etc/systemd/system/aether-server.service.d/statedir.conf
systemctl daemon-reload
systemctl restart aether-server`)
	h.waitServing("aether-server")
	check()
	h.must(`systemctl stop aether-server
timeout 10 aether-server serve --config /etc/aether/server.conf >/root/serve.log 2>&1; test $? = 124`)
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
