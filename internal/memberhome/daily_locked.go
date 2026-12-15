package memberhome

import (
	"slices"
	"strings"
)

// HomeLocked reports whether rel, a path relative to the home, is a
// credential file the home keeps from every editor.
func HomeLocked(rel string) bool {
	return homeLocked(rel)
}

// SignInPlaces are the home-relative places where the home keeps a
// sign-in or a credential, file or folder: its own credential files, each
// shipped agent's logins and account config, and each server-wide agent
// definition's logins.
func (m *Manager) SignInPlaces() []string {
	var places []string
	for _, p := range homeCredentialPaths {
		places = append(places, strings.TrimSuffix(p, "/"))
	}
	places = append(places, pinnedLoginPaths()...)
	return append(places, m.definedLogins...)
}

// HomeCredentialPaths are the credential files the home knows by where
// they are; one ending in a slash covers everything below it but *.pub.
func HomeCredentialPaths() []string {
	return slices.Clone(homeCredentialPaths)
}
