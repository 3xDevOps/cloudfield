//go:build integration && linux

package server

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

func TestIntegrationSystemdFreshInstall(t *testing.T) {
	server, client := os.Getenv(systemdTreeEnv), os.Getenv(systemdClientEnv)
	if server == "" || client == "" {
		t.Skipf("set %s and %s to the cloudfield-server and cloudfield binaries", systemdTreeEnv, systemdClientEnv)
	}
	if out, err := dockerOut("info", "--format", "{{.ServerVersion}}"); err != nil {
		t.Fatalf("Docker does not answer: %v\n%s", err, out)
	}
	requireHostKernelUnchanged(t)
	removeExpiredSystemdHosts(t)
	for _, rel := range systemdReleasesToRun(t) {
		t.Run(rel.base, func(t *testing.T) {
			h := startSystemdHost(t, rel, buildSystemdImage(t, rel))
			h.install(server, client)
			h.must(`systemctl is-enabled -q cloudfield-server
test "$(cloudfield-server config path)" = /etc/cloudfield/server.conf
for file in /etc/systemd/system/cloudfield-server.service /etc/systemd/system/cloudfield.slice /etc/cloudfield/server.conf /var/lib/cloudfield/cloudfield.db; do
  test -f "$file" && test ! -L "$file" || exit 1
done
test "$(stat -c %a /var/lib/cloudfield)" = 700
systemd-analyze verify cloudfield-server.service cloudfield.slice`)
			h.linkClient()
			h.requireWorkspace()
			key := h.hostKey("/var/lib/cloudfield")
			h.must(`systemctl stop cloudfield-server
tar czf /root/data.tgz -C /var/lib cloudfield
mv /var/lib/cloudfield /var/lib/cloudfield.aside
tar xzf /root/data.tgz -C /var/lib
systemctl start cloudfield-server`)
			h.waitServing("cloudfield-server")
			h.requireWorkspace()
			if got := h.hostKey("/var/lib/cloudfield"); got != key {
				t.Fatalf("restored key %s, want %s", got, key)
			}
			h.checkSetAsideKey()
		})
	}
}

// guideBlock is the one sh block of docs/server-recovery.md that holds text, less
// its sudo.
func guideBlock(t *testing.T, text string) string {
	t.Helper()
	guide, err := os.ReadFile("../../docs/server-recovery.md")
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
		t.Fatalf("docs/server-recovery.md has %d sh blocks holding %q, want 1", len(found), text)
	}
	return found[0]
}

// paste runs block with sh without -e, as a shell runs lines pasted into it.
func (h *systemdHost) paste(block string) {
	h.t.Helper()
	h.must("sh -c " + shellquote.Quote(block))
}

// journalLine waits for the last line of unit's journal that holds text and
// returns it.
func (h *systemdHost) journalLine(unit, text string) string {
	h.t.Helper()
	grep := "journalctl -u " + unit + " -o cat | grep -F " + shellquote.Quote(text) + " | tail -n 1"
	h.waitShell(time.Minute, "the refusal in the journal", "test -n \"$("+grep+")\"")
	return h.must(grep)
}

func (h *systemdHost) checkSetAsideKey() {
	t := h.t
	key := h.hostKey("/var/lib/cloudfield")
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
		h.must("systemctl reset-failed cloudfield-server")
		h.startFails("cloudfield-server", 1)
		refusal := h.journalLine("cloudfield-server", "refusing to start: a start would make a new host key in /var/lib/cloudfield, and every member's client would report a host key change"+
			". Found: data-dir /var/lib/cloudfield holds cloudfield.db (modified ")
		if !strings.Contains(refusal, ") and no ssh/host_ed25519_key; "+step.found) || !strings.HasSuffix(refusal, ", set aside by a restore. See docs/install.md") {
			t.Fatalf("refusal %q, want it to list %q", refusal, step.found)
		}
		h.must("test ! -e /var/lib/cloudfield/ssh/host_ed25519_key")
		if step.aside == "" {
			continue
		}
		h.paste(strings.Replace(copyBack, printedPaths, " sh "+step.aside+" /var/lib/cloudfield &&", 1))
		h.waitServing("cloudfield-server")
		h.requireWorkspace()
		if got := h.hostKey("/var/lib/cloudfield"); got != key {
			t.Fatalf("host key after the copy-back from %s is %s, want %s", step.aside, got, key)
		}
	}
}
