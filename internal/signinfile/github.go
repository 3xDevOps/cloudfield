package signinfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"gopkg.in/yaml.v3"
)

// GitHubFile is gh's login file, relative to the home.
const GitHubFile = ".config/gh/hosts.yml"

// githubFields are the keys of gh's github.com entry a sign-ins file
// carries.
var githubFields = []string{"oauth_token", "user", "git_protocol"}

// githubMaxBytes and githubMaxDepth bound the hosts.yml GitHubFields
// reads: gh writes a few hundred bytes, at most four mappings deep, the
// last holding scalars.
const (
	githubMaxBytes = 64 << 10
	githubMaxDepth = 5
)

var errNotGitHubYAML = errors.New("not the YAML gh writes")

// GitHubFields returns the token, user and protocol of the github.com entry of
// gh's hosts.yml, and names, sorted, what it dropped: every other key of
// that entry and every other host. The token is the entry's, or the active
// user's under users when gh keeps it only there. No github.com entry with
// a token returns no fields. Only the shape gh writes is read: mappings of
// plain scalars, with no anchor, alias, merge key, tag or repeated key. An
// error never holds the file's content.
func GitHubFields(data []byte) (fields map[string]json.RawMessage, dropped []string, err error) {
	if len(data) > githubMaxBytes {
		return nil, nil, errNotGitHubYAML
	}
	defer func() {
		if recover() != nil {
			fields, dropped, err = nil, nil, errNotGitHubYAML
		}
	}()
	// One document, as gh reads it: GitHubHosts would write the first alone
	// and drop the rest.
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	switch err := dec.Decode(&doc); {
	case errors.Is(err, io.EOF):
		return nil, nil, nil
	case err != nil:
		return nil, nil, errNotGitHubYAML
	}
	if !errors.Is(dec.Decode(new(yaml.Node)), io.EOF) {
		return nil, nil, errNotGitHubYAML
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || !plainTree(doc.Content[0], 1) {
		return nil, nil, errNotGitHubYAML
	}
	hosts, ok := mapping(doc.Content[0])
	if !ok {
		return nil, nil, errNotGitHubYAML
	}
	var entry map[string]*yaml.Node
	for host, value := range hosts {
		if host != "github.com" {
			dropped = append(dropped, host)
			continue
		}
		if entry, ok = mapping(value); !ok {
			return nil, nil, errNotGitHubYAML
		}
	}
	values := map[string]string{}
	for key, value := range entry {
		if text, ok := str(value); ok && slices.Contains(githubFields, key) {
			values[key] = text
		} else if key != "users" {
			dropped = append(dropped, "github.com."+key)
		}
	}
	if users, ok := mapping(entry["users"]); ok && values["oauth_token"] == "" {
		if active, ok := mapping(users[values["user"]]); ok {
			if token, ok := str(active["oauth_token"]); ok {
				values["oauth_token"] = token
			}
		}
	}
	if _, ok := entry["users"]; ok {
		dropped = append(dropped, "github.com.users")
	}
	slices.Sort(dropped)
	if values["oauth_token"] == "" {
		return nil, dropped, nil
	}
	fields = map[string]json.RawMessage{}
	for key, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, nil, err
		}
		fields[key] = raw
	}
	return fields, dropped, nil
}

// GitHubSignedIn reports whether gh's hosts.yml holds a token for
// github.com: the entry's own or that of any user under users, the active
// one or not. Unlike GitHubFields, which reads the token gh uses, it finds
// every token an import would replace. data must be the shape GitHubFields
// reads.
func GitHubSignedIn(data []byte) (bool, error) {
	if _, _, err := GitHubFields(data); err != nil {
		return false, err
	}
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil {
		return false, errNotGitHubYAML
	}
	if doc.Kind == 0 {
		return false, nil
	}
	hosts, _ := mapping(doc.Content[0])
	entry, ok := mapping(hosts["github.com"])
	if !ok {
		return false, nil
	}
	if token, _ := str(entry["oauth_token"]); token != "" {
		return true, nil
	}
	users, _ := mapping(entry["users"])
	for _, user := range users {
		fields, _ := mapping(user)
		if token, _ := str(fields["oauth_token"]); token != "" {
			return true, nil
		}
	}
	return false, nil
}

// plainTree reports whether n, at depth, and everything under it are
// mappings and scalars as gh writes them: no anchor, alias, explicit tag,
// merge key or repeated key, and no deeper than githubMaxDepth.
func plainTree(n *yaml.Node, depth int) bool {
	if depth > githubMaxDepth || n.Anchor != "" || n.Style&yaml.TaggedStyle != 0 {
		return false
	}
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Tag != "!!merge"
	case yaml.MappingNode:
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i]
			if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" || seen[key.Value] ||
				!plainTree(key, depth) || !plainTree(n.Content[i+1], depth+1) {
				return false
			}
			seen[key.Value] = true
		}
		return len(n.Content)%2 == 0
	default:
		return false
	}
}

// mapping returns the entries of a mapping node checked by plainTree.
func mapping(n *yaml.Node) (map[string]*yaml.Node, bool) {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, false
	}
	m := make(map[string]*yaml.Node, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		m[n.Content[i].Value] = n.Content[i+1]
	}
	return m, true
}

// str returns the text of a string scalar node.
func str(n *yaml.Node) (string, bool) {
	if n == nil || n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" {
		return "", false
	}
	return n.Value, true
}
