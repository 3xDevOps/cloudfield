//go:build kvm

package vm

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestKVMManagedExecReapsOrphans runs, in a guest whose kernel has no
// /proc/<pid>/task/<tid>/children, a managed exec that leaves orphans which
// exit, and counts the zombies left under the exec's supervisor.
func TestKVMManagedExecReapsOrphans(t *testing.T) {
	e := kvmEngine(t)
	key := "run-vmtest-reap"
	kvmSession(t, e, key, runtime.Mount{HostPath: e.cfg.Helper, ContainerPath: coordtransport.CLIPath, ReadOnly: true, Kind: runtime.MountServerBinary})
	m, err := e.startManagedExec(t.Context(), key, runtime.ExecSpec{
		Argv: []string{"/bin/sh", "-c", `supervisor=$PPID
zombies() {
	n=0
	for stat in /proc/[0-9]*/stat; do
		read -r line 2>/dev/null < "$stat" || continue
		set -- ${line##*) }
		[ "$1" = Z ] && [ "$2" = "$supervisor" ] && n=$((n + 1))
	done
	echo "$n"
}
i=0
while [ "$i" -lt 200 ]; do (sleep 0.1 &); i=$((i + 1)); done
sleep 1
tries=0
while [ "$(zombies)" -gt 0 ] && [ "$tries" -lt 50 ]; do sleep 0.1; tries=$((tries + 1)); done
echo "zombies=$(zombies)"
exit 42`},
		CreationKey: "reap-orphans",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	readUntil(t, m.Attachment(), "zombies=0")
	if st, err := m.Wait(t.Context()); err != nil || st.Code != 42 {
		t.Errorf("the exec's exit = %+v, %v; want 42", st, err)
	}
	_ = m.Detach()
}
