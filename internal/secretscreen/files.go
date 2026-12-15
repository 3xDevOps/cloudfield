package secretscreen

import (
	"cmp"
	"fmt"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/profile"
)

// credentialFiles are the credential files the files rule refuses, by
// family. A pattern is a path.Match pattern of one lower-case path
// component, or "dir/name" for a name in a folder; either matches at any
// depth. No pattern matches a public key, *.pub.
var credentialFiles = map[string][]string{
	"logins": {".netrc", "_netrc", ".authinfo", ".authinfo.gpg", ".git-credentials", "gh/hosts.yml", ".config/hub", "glab-cli/config.yml",
		".fly/config.yml", ".htpasswd", ".vault-token", ".pgpass", ".my.cnf", ".mylogin.cnf", ".s3cfg", ".boto", ".passwd-s3fs",
		".dockercfg", ".docker/config.json", "op/config", "rclone.conf", ".smbcredentials", "ngrok.yml", ".fetchmailrc", ".msmtprc"},
	"keys": {".ssh/*", ".gnupg/*", "id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*", "id_xmss*", "private_key", "secring.*", "*private*.asc",
		"*.key", "*.pem", "*.p8", "*.pk8", "*.p12", "*.pkcs12", "*.pfx", "*.jks", "*.jceks", "*.bks", "*.keystore", "*.keychain",
		"*.keychain-db", "*.snk", "*.ppk", "*.kdbx", "*.kdb", "age/keys.txt", "*.ovpn", "wg[0-9]*.conf", "wireguard/*.conf"},
	"package managers": {".npmrc", ".yarnrc", ".yarnrc.yml", ".pypirc", "pip.conf", "pip.ini", "pypoetry/auth.toml", ".m2/settings.xml",
		"settings-security.xml", ".gradle/gradle.properties", "key.properties", "nuget/nuget.config", "credentials.toml", ".credentials",
		".bundle/config", ".gem/credentials"},
	"cloud CLIs": {".kube/*", "kubeconfig", "*.kubeconfig", ".aws/*", ".azure/*", "gcloud/*", "application_default_credentials.json",
		"serviceaccountkey.json", "service-account*.json", "service_account*.json", "client_secret*.json", ".wrangler/config",
		"doctl/config.yaml", ".oci/*", ".databrickscfg", "hcloud/cli.toml", "scw/config.yaml", ".cloudflared/*",
		"configstore/firebase-tools.json", ".supabase/access-token"},
	"infrastructure": {"*.tfstate", "*.tfstate.*", "*.tfvars", "*.tfvars.json", "*.pkrvars.hcl", "tfplan", "*.tfplan", ".terraformrc",
		"terraform.rc", "credentials.tfrc.json", ".pulumi/*", ".vault_pass*", "vault_pass*"},
	"history": {".*_history", ".*_history-*", "python_history", "fish_history", "consolehost_history.txt", ".history", ".zhistory",
		".histfile", "zsh/history", "bash/history", ".bash_sessions/*", ".zsh_sessions/*", ".dbshell"},
	"dotenv": {".env", ".env.*", ".env-*", ".env_*", ".env~", "#.env#", "*.env", ".envrc", ".envrc.*", ".envs/*", ".flaskenv",
		".dev.vars", ".dev.vars.*", "env.local", "env.production", "env.development"},
	"app secrets": {"secrets.yml", "secrets.yaml", "secrets.json", "secrets.toml", "secrets.properties", "secrets.ini", "secrets.xml",
		"secrets.txt", ".secrets", "secret.yml", "secret.yaml", "secret.json", ".secret", "local.settings.json", "local_settings.py",
		"settings_local.py", "wp-config.php", "datasources.local.xml", ".vscode/sftp.json", "sftp-config.json", ".ftpconfig"},
	"databases": {"*.db", "*.db-*", "*.db3", "*.sqlite", "*.sqlite3", "*.sqlitedb", "*.s3db", "*.sl3", "*.sqlite-*", "*.sqlite3-*",
		"*.duckdb", "*.realm", "*.mdb", "*.accdb", "*.mdf", "*.ldf", "dump.rdb", "login data", "web data", "default/cookies",
		"profile */cookies", "logins.json"},
}

// CredentialFile reports whether p, a slash-separated path in a checkout,
// is a credential file: any of its components, at any depth and in any
// case, matches credentialFiles or names one of the member home's
// credential files.
func CredentialFile(p string) bool {
	p = path.Clean(p)
	if profile.DeniedBasename(p, memberhome.ShippedDenyNames()) {
		return true
	}
	parts := strings.Split(strings.ToLower(p), "/")
	if strings.HasSuffix(parts[len(parts)-1], ".pub") {
		return false
	}
	for i, part := range parts {
		for _, patterns := range credentialFiles {
			for _, pattern := range patterns {
				dir, name, inDir := strings.Cut(pattern, "/")
				if !inDir {
					if match(dir, part) {
						return true
					}
				} else if i+1 < len(parts) && match(dir, part) && match(name, parts[i+1]) {
					return true
				}
			}
		}
	}
	return false
}

// CredentialPath reports whether real, a file's path with every link in it
// resolved, is a credential file by any of its parts, absolute or not. A
// reader judges it besides the name the caller gave, which a link, or a
// root that is one, can make innocent.
func CredentialPath(real string) bool {
	return CredentialFile(strings.TrimPrefix(path.Clean(filepath.ToSlash(real)), "/"))
}

// listing is v, a listing of paths relative to root, without the items
// that name a credential file, at any depth: a path, an entry whose Keys
// fields are paths, an array whose first item is a path, and each key of a
// map. What an item holds is a listing below it, whose paths are judged
// both as relative to root and to chain, the path of the item above.
func (f Files) listing(v any, root, chain string) any {
	switch v := v.(type) {
	case []any:
		kept := make([]any, 0, len(v))
		for _, item := range v {
			if filtered, ok := f.item(item, root, chain); ok {
				kept = append(kept, filtered)
			}
		}
		return kept
	case map[string]any:
		for key, value := range v {
			filtered, ok := f.item(value, root, path.Join(chain, key))
			if ok && !f.credential(root, chain, key) {
				v[key] = filtered
			} else {
				delete(v, key)
			}
		}
	}
	return v
}

// item is a listed item with what it holds filtered, and false when it
// names a credential file.
func (f Files) item(item any, root, chain string) (any, bool) {
	switch item := item.(type) {
	case string:
		return item, !f.credential(root, chain, item)
	case []any:
		first, ok := firstString(item)
		if !ok {
			return f.listing(item, root, chain), true
		}
		if f.credential(root, chain, first) {
			return nil, false
		}
		for i := 1; i < len(item); i++ {
			item[i] = f.below(item[i], root, path.Join(chain, first))
		}
	case map[string]any:
		own := ""
		for _, key := range f.Keys {
			if p, ok := item[key].(string); ok {
				if f.credential(root, chain, p) {
					return nil, false
				}
				own = cmp.Or(own, p)
			}
		}
		for key, value := range item {
			item[key] = f.below(value, root, path.Join(chain, own))
		}
	}
	return item, true
}

func firstString(items []any) (string, bool) {
	if len(items) == 0 {
		return "", false
	}
	s, ok := items[0].(string)
	return s, ok
}

// below is v, a value an item holds, filtered as a listing when it is one.
func (f Files) below(v any, root, chain string) any {
	switch v.(type) {
	case []any, map[string]any:
		return f.listing(v, root, chain)
	}
	return v
}

func (f Files) credential(root, chain, p string) bool {
	return CredentialFile(path.Join(root, p)) || CredentialFile(path.Join(chain, p))
}

// Check refuses a Shape whose files rule names something that cannot
// match: a Read or Dir that is not a string field of its Params, a List its
// Fields do not keep, or a key of Keys its Fields do not list as
// List[].key; a Plain or Digests path its Fields do not keep or that lies
// under Environment; or a Picture its Fields do not list.
func Check(s Shape) error {
	if s.Picture != "" && !slices.Contains(s.Fields, s.Picture) {
		return fmt.Errorf("secretscreen: the fields do not list the picture field %q", s.Picture)
	}
	for _, kind := range []struct {
		name  string
		paths []string
	}{{"plain", s.Plain}, {"digest", s.Digests}} {
		for _, p := range kind.paths {
			if !slices.ContainsFunc(s.Fields, func(f string) bool { return within(p, f) }) {
				return fmt.Errorf("secretscreen: the fields do not keep the %s field %q", kind.name, p)
			}
			if slices.ContainsFunc(s.Environment, func(e string) bool { return within(p, e) }) {
				return fmt.Errorf("secretscreen: the %s field %q is under an environment field", kind.name, p)
			}
		}
	}
	for _, field := range []string{s.Files.Read, s.Files.Dir} {
		if field != "" && !stringParam(s.Params, field) {
			return fmt.Errorf("secretscreen: the params have no string field %q", field)
		}
	}
	if list := s.Files.List; list != "" && !slices.ContainsFunc(s.Fields, func(f string) bool { return within(f, list) || within(list, f) }) {
		return fmt.Errorf("secretscreen: the fields do not keep the list %q", list)
	}
	for _, key := range s.Files.Keys {
		want := steps(s.Files.List + "[]." + key)
		if s.Files.List == "" || !slices.ContainsFunc(s.Fields, func(f string) bool { return slices.Equal(steps(f), want) }) {
			return fmt.Errorf("secretscreen: the fields do not list %s[].%s", s.Files.List, key)
		}
	}
	return nil
}

// within reports whether path p is at or below path of.
func within(p, of string) bool {
	below, at := steps(p), steps(of)
	return len(below) >= len(at) && slices.Equal(below[:len(at)], at)
}

// stringParam reports whether a params value of typ's type has a string
// field encoded as name.
func stringParam(typ any, name string) bool {
	if typ == nil {
		return false
	}
	t := reflect.TypeOf(typ)
	if t.Kind() != reflect.Struct {
		return false
	}
	for _, f := range reflect.VisibleFields(t) {
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.IsExported() && !f.Anonymous && f.Type.Kind() == reflect.String && cmp.Or(tag, f.Name) == name {
			return true
		}
	}
	return false
}

func match(pattern, name string) bool {
	ok, _ := path.Match(pattern, name)
	return ok
}
