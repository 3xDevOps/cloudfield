package secretscreen

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/profile"
)

// credentialFiles are the credential files the files rule refuses, by
// family. A pattern is a path.Match pattern of one lower-case path
// component, or "dir/name" for a name in a folder; either matches at any
// depth. A folder pattern never matches a public key, *.pub.
var credentialFiles = map[string][]string{
	"logins":           {".netrc", "_netrc", ".git-credentials", "gh/hosts.yml", ".htpasswd", ".vault-token", ".pgpass", ".my.cnf", ".mylogin.cnf", ".s3cfg", ".boto", ".dockercfg", ".docker/config.json", "op/config"},
	"keys":             {".ssh/*", ".gnupg/*", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_ecdsa_sk", "id_ed25519_sk", "id_xmss", "*.key", "*.pem", "*.p8", "*.p12", "*.pfx", "*.jks", "*.keystore", "*.ppk", "*.kdbx", "age/keys.txt", "*.ovpn", "wg[0-9]*.conf"},
	"package managers": {".npmrc", ".yarnrc", ".yarnrc.yml", ".pypirc", "pip.conf", "pip.ini", ".m2/settings.xml", "settings-security.xml", ".gradle/gradle.properties", "nuget/nuget.config", "credentials.toml", ".bundle/config", ".gem/credentials"},
	"cloud CLIs":       {".kube/*", "kubeconfig", "*.kubeconfig", ".aws/*", ".azure/*", "gcloud/*", "application_default_credentials.json", ".wrangler/config", "doctl/config.yaml", ".oci/*"},
	"infrastructure":   {"*.tfstate", "*.tfstate.backup", "*.tfvars", "*.tfvars.json", ".terraformrc", "terraform.rc", "credentials.tfrc.json"},
	"history":          {".*_history", "fish_history", ".history"},
	"dotenv":           {".env", ".env.*", ".env-*", ".env_*", "*.env", ".envrc", ".flaskenv", ".dev.vars", "env.local"},
	"app secrets":      {"secrets.yml", "secrets.yaml", "secrets.json", "secrets.toml", ".secrets", "local.settings.json", "datasources.local.xml", ".vscode/sftp.json"},
	"databases":        {"*.db", "*.db-*", "*.sqlite", "*.sqlite3", "*.sqlite-*", "*.sqlite3-*", "*.mdb"},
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
	public := strings.HasSuffix(parts[len(parts)-1], ".pub")
	for i, part := range parts {
		for _, patterns := range credentialFiles {
			for _, pattern := range patterns {
				dir, name, inDir := strings.Cut(pattern, "/")
				if !inDir {
					if match(dir, part) {
						return true
					}
				} else if !public && i+1 < len(parts) && match(dir, part) && match(name, parts[i+1]) {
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

func match(pattern, name string) bool {
	ok, _ := path.Match(pattern, name)
	return ok
}
