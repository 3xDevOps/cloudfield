package protocol

import (
	"fmt"
	"strings"
)

// MachinesOff is why no session runs on a joined machine while the server
// lacks the settings missing names, what those settings do, and what turns them
// on: the same words wherever a person meets it. command is the server's command on its host.
func MachinesOff(missing []string, command string) string {
	if len(missing) == 0 {
		return ""
	}
	names := missing[0]
	if last := len(missing) - 1; last > 0 {
		names = strings.Join(missing[:last], ", ") + " and " + missing[last]
	}
	var does []string
	set := make([]string, 0, len(missing))
	for _, name := range missing {
		value := "true"
		switch name {
		case "session-runtime":
			value = "vm"
		case "durable-commits":
			does = append(does, "durable-commits writes each change to disk before it is reported as saved")
		case "carry-git-work":
			does = append(does, "carry-git-work keeps stashes and unfinished git work when a session's VM is replaced")
		}
		set = append(set, fmt.Sprintf("`sudo %s config set %s %s`", command, name, value))
	}
	why := ""
	if len(does) > 0 {
		why = " " + strings.Join(does, "; ") + "."
	}
	return fmt.Sprintf("Sessions can't run on joined machines yet: turn on %s on the main machine, then restart it.%s Run %s there.", names, why, strings.Join(set, ", "))
}
