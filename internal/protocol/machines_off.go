package protocol

import (
	"fmt"
	"strings"
)

// MachinesOff is why no session runs on a joined machine while the server
// lacks the settings missing names, and what turns them on: the same words
// wherever a person meets it. command is the server's command on its host.
func MachinesOff(missing []string, command string) string {
	if len(missing) == 0 {
		return ""
	}
	names := missing[0]
	if last := len(missing) - 1; last > 0 {
		names = strings.Join(missing[:last], ", ") + " and " + missing[last]
	}
	set := make([]string, 0, len(missing))
	for _, name := range missing {
		value := "true"
		if name == "session-runtime" {
			value = "vm"
		}
		set = append(set, fmt.Sprintf("`sudo %s config set %s %s`", command, name, value))
	}
	return fmt.Sprintf("Sessions can't run on joined machines yet: turn on %s on the main server, then restart it. Run %s there.", names, strings.Join(set, ", "))
}
