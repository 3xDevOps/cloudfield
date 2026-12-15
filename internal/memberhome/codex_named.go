package memberhome

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
	"github.com/pelletier/go-toml/v2"
)

func codexIdentity(dir *os.Root) (LoginIdentity, error) {
	data, err := readRegularFile(dir, codexCredentialPath, 128<<10)
	if err != nil || len(data) == 0 {
		return LoginIdentity{}, err
	}
	return CodexIdentity(data)
}

func CodexIdentity(data []byte) (LoginIdentity, error) {
	mode, err := signinfile.CodexMode(data)
	// Match CodexMode's exact JSON keys. Struct unmarshaling also accepts
	// case variants, which can overwrite the fields Codex actually uses.
	var auth map[string]any
	if err == nil && json.Unmarshal(data, &auth) == nil && auth["personal_access_token"] == nil && auth["bedrock_api_key"] == nil && auth["bedrock_access_keys"] == nil {
		key, _ := auth["OPENAI_API_KEY"].(string)
		tokens, _ := auth["tokens"].(map[string]any)
		access, _ := tokens["access_token"].(string)
		refresh, _ := tokens["refresh_token"].(string)
		account, _ := tokens["account_id"].(string)
		switch {
		case mode == signinfile.CodexAPIKey && strings.TrimSpace(key) != "" && auth["tokens"] == nil:
			digest := sha256.Sum256([]byte(key))
			return LoginIdentity{Kind: LoginAPIKey, CodexAccount: hex.EncodeToString(digest[:])}, nil
		case mode == signinfile.CodexChatGPT && (auth["OPENAI_API_KEY"] == nil || auth["OPENAI_API_KEY"] == "") && strings.TrimSpace(access) != "" && strings.TrimSpace(refresh) != "" && strings.TrimSpace(account) != "":
			digest := sha256.Sum256([]byte(account))
			return LoginIdentity{Kind: LoginSubscription, CodexAccount: hex.EncodeToString(digest[:])}, nil
		}
	}
	return LoginIdentity{}, errors.New("the Codex auth.json file must hold exactly one complete ChatGPT or API key login")
}

func (l *Logins) CodexConfig(account domain.Account) ([]byte, error) {
	dir, err := l.openLogin(account.Member, "codex", account.Login)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	return codexConfig(dir)
}

// CheckCodexSetup verifies the settled home before Docker releases or reuses it.
func CheckCodexSetup(base string) error {
	dir, err := openManagedRoot(base, false)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if _, err = codexConfig(dir); err != nil {
		return err
	}
	data, err := readRegularFile(dir, loginIdentity, maxProfileBytes)
	if err != nil {
		return err
	}
	var recorded LoginIdentity
	current, err := codexIdentity(dir)
	if err != nil {
		return err
	}
	if current.Kind == "" || json.Unmarshal(data, &recorded) != nil || current != recorded {
		return errors.New("the named Codex login no longer matches its recorded identity")
	}
	return nil
}

// CodexConfigPath is the home's Codex config file.
const CodexConfigPath = ".codex/config.toml"

// CodexSignInKeys are the top-level keys of CodexConfigPath that decide how
// Codex signs in, where it keeps that sign-in, or where it keeps its state.
var CodexSignInKeys = []string{"cli_auth_credentials_store", "model_provider", "model_providers", "openai_base_url", "chatgpt_base_url", "forced_login_method",
	"forced_chatgpt_workspace_id", "profile", "profiles", "sqlite_home", "auth", "auth_mode", "experimental_bearer_token"}

func codexConfig(dir *os.Root) ([]byte, error) {
	data, err := readRegularFile(dir, CodexConfigPath, maxIdentityConfigBytes)
	if err != nil {
		return nil, err
	}
	var config map[string]any
	if len(data) > 0 && toml.Unmarshal(data, &config) != nil {
		return nil, errors.New("invalid config.toml in the Codex login")
	}
	for key, v := range config {
		switch {
		case key == "cli_auth_credentials_store":
			if v != "file" {
				return nil, errors.New("a named Codex login requires cli_auth_credentials_store = \"file\"")
			}
		case slices.Contains(CodexSignInKeys, key):
			return nil, fmt.Errorf("%s in config.toml conflicts with a named Codex login", key)
		}
	}
	if env, err := readRegularFile(dir, ".codex/.env", maxIdentityConfigBytes); err != nil || len(env) > 0 {
		return nil, errors.New("a named Codex login cannot load .codex/.env")
	}
	return data, nil
}

// Preserve conversation state. A key rotation publishes the new fingerprint
// first so interruption leaves a mismatch that only another rotation can fix.
func (l *Logins) ReplaceCodex(member domain.MemberID, from, to domain.LoginID, identity LoginIdentity) error {
	src, err := l.rel(member, "codex", from)
	if err != nil {
		return err
	}
	dst, err := l.rel(member, "codex", to)
	if err != nil {
		return err
	}
	root, err := openManagedRoot(l.root, false)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if identity.Kind == LoginAPIKey {
		if err := l.Settle(member, "codex", from, identity); err != nil {
			return err
		}
		if err := root.Rename(path.Join(src, loginIdentity), path.Join(dst, loginIdentity)); err != nil {
			return err
		}
	}
	return root.Rename(path.Join(src, codexCredentialPath), path.Join(dst, codexCredentialPath))
}
