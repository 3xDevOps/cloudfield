package signinfile

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"gopkg.in/yaml.v3"
)

// GitHubFile is gh's login file, relative to the home.
const GitHubFile = ".config/gh/hosts.yml"

// githubFields are the keys of gh's github.com entry a sign-ins file
// carries.
var githubFields = []string{"oauth_token", "user", "git_protocol"}

// GitHubFields returns the token, user and protocol of the github.com entry of
// gh's hosts.yml, and names, sorted, what it dropped: every other key of
// that entry and every other host. The token is the entry's, or the active
// user's under users when gh keeps it only there. No github.com entry with
// a token returns no fields. An error never holds the file's content.
func GitHubFields(data []byte) (map[string]json.RawMessage, []string, error) {
	var hosts map[string]map[string]any
	if yaml.Unmarshal(data, &hosts) != nil {
		return nil, nil, errors.New("not the YAML gh writes")
	}
	var dropped []string
	for _, host := range slices.Sorted(maps.Keys(hosts)) {
		if host != "github.com" {
			dropped = append(dropped, host)
		}
	}
	entry := hosts["github.com"]
	user, _ := entry["user"].(string)
	if token, _ := entry["oauth_token"].(string); token == "" {
		if users, ok := entry["users"].(map[string]any); ok {
			if active, ok := users[user].(map[string]any); ok {
				entry["oauth_token"] = active["oauth_token"]
			}
		}
	}
	if token, _ := entry["oauth_token"].(string); token == "" {
		return nil, dropped, nil
	}
	fields := map[string]json.RawMessage{}
	for _, key := range slices.Sorted(maps.Keys(entry)) {
		value, ok := entry[key].(string)
		if !slices.Contains(githubFields, key) || !ok {
			dropped = append(dropped, "github.com."+key)
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, nil, err
		}
		fields[key] = raw
	}
	slices.Sort(dropped)
	return fields, dropped, nil
}
