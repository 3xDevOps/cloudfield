package protocol

import "testing"

func TestMachinesOffExplainsOnlyTheMissingSettings(t *testing.T) {
	for want, missing := range map[string][]string{
		"": nil,
		"Sessions can't run on joined machines yet: turn on session-runtime on the main machine, then restart it. Run `sudo cfd-server config set session-runtime vm` there.":                                                                                                                                                                                                                                         {"session-runtime"},
		"Sessions can't run on joined machines yet: turn on durable-commits and carry-git-work on the main machine, then restart it. durable-commits writes each change to disk before it is reported as saved; carry-git-work keeps stashes and unfinished git work when a session's VM is replaced. Run `sudo cfd-server config set durable-commits true`, `sudo cfd-server config set carry-git-work true` there.": {"durable-commits", "carry-git-work"},
	} {
		if got := MachinesOff(missing, "cfd-server"); got != want {
			t.Errorf("MachinesOff(%q)\n got %s\nwant %s", missing, got, want)
		}
	}
}
