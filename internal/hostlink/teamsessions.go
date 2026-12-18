package hostlink

// KeepTeamsApart records, on a machine that joined, its own choice to keep
// each team's session VMs apart. Nothing here turns it off.
func KeepTeamsApart(dataDir string) error {
	l, err := ReadLink(dataDir)
	if err != nil || l.TeamSessions {
		return err
	}
	l.TeamSessions = true
	return writeJSON(linkPath(dataDir), l)
}
