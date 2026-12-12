package memberhome

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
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
	var auth struct {
		Key           string `json:"OPENAI_API_KEY"`
		Personal      any    `json:"personal_access_token"`
		Bedrock       any    `json:"bedrock_api_key"`
		BedrockAccess any    `json:"bedrock_access_keys"`
		Tokens        *struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
			Account string `json:"account_id"`
		} `json:"tokens"`
	}
	if err == nil && json.Unmarshal(data, &auth) == nil && auth.Personal == nil && auth.Bedrock == nil && auth.BedrockAccess == nil {
		switch {
		case mode == signinfile.CodexAPIKey && strings.TrimSpace(auth.Key) != "" && auth.Tokens == nil:
			digest := sha256.Sum256([]byte(auth.Key))
			return LoginIdentity{Kind: LoginAPIKey, CodexAccount: hex.EncodeToString(digest[:])}, nil
		case mode == signinfile.CodexChatGPT && auth.Key == "" && auth.Tokens != nil && strings.TrimSpace(auth.Tokens.Access) != "" && strings.TrimSpace(auth.Tokens.Refresh) != "" && strings.TrimSpace(auth.Tokens.Account) != "":
			digest := sha256.Sum256([]byte(auth.Tokens.Account))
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

// CheckCodexSetup checks the files again after the workspace setup script
// and before Docker releases the agent.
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
		return errors.New("the named Codex login changed during setup")
	}
	return nil
}

func codexConfig(dir *os.Root) ([]byte, error) {
	data, err := readRegularFile(dir, ".codex/config.toml", maxIdentityConfigBytes)
	if err != nil {
		return nil, err
	}
	var config map[string]any
	if len(data) > 0 && toml.Unmarshal(data, &config) != nil {
		return nil, errors.New("invalid config.toml in the Codex login")
	}
	for key, v := range config {
		switch key {
		case "cli_auth_credentials_store":
			if v != "file" {
				return nil, errors.New("a named Codex login requires cli_auth_credentials_store = \"file\"")
			}
		case "model_provider", "model_providers", "openai_base_url", "chatgpt_base_url", "forced_login_method", "forced_chatgpt_workspace_id", "profile", "profiles", "sqlite_home", "auth", "auth_mode", "experimental_bearer_token":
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
