package hostlink

// SetTeamSessions records, on a machine that joined, its own choice to
// keep each team's session VMs apart, or to stop.
func SetTeamSessions(dataDir string, on bool) error {
	l, err := ReadLink(dataDir)
	if err != nil || l.TeamSessions == on {
		return err
	}
	l.TeamSessions = on
	return writeJSON(linkPath(dataDir), l)
}
