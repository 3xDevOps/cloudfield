package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"golang.org/x/term"
)

const codexExecBilling = "In Background codex exec, CODEX_API_KEY overrides the saved login."

func loginCodexKey(c *protocol.Client, in *os.File, out io.Writer, replace bool, name string) error {
	added := ""
	if name != "" {
		added = "--as"
	}
	logins, err := signInLogins(c, "codex", added)
	if err != nil {
		return err
	}
	if name != "" && !replace && slices.ContainsFunc(logins, func(l protocol.AgentLogin) bool { return l.Name == name }) {
		return fmt.Errorf("you already have a Codex login named %q. Choose another name or use --replace with the same sign-in method", name)
	}
	agent, found, err := lookupAgent(c, "codex")
	if err != nil {
		return err
	}
	if !found || agent.Source != "shipped" || !agent.APIKeyLogin {
		return errors.New("this server does not offer API key sign-in for the shipped Codex agent")
	}
	if !agent.Installed {
		return errors.New(named("install Codex first with cloudfield agent add codex"))
	}
	params := protocol.AgentLoginAPIKeyParams{Agent: "codex", Name: name, Replace: replace}
	if name != "" && replace {
		id, lookupErr := codexReplacementID(logins, name, "api_key")
		if lookupErr != nil {
			return lookupErr
		}
		params.Name, params.LoginID = "", id
	}
	if name == "" {
		if agent.LoginFound != nil && *agent.LoginFound && !replace {
			return errors.New(named("a Codex login is already saved. Saving an API key replaces it across all workspaces. To continue, run cloudfield agent login codex --with-api-key --replace"))
		}
		if err = checkDefaultSignIn(c, agent); err != nil {
			return err
		}
	}
	var raw []byte
	if fd := int(in.Fd()); term.IsTerminal(fd) {
		if name != "" {
			fmt.Fprintln(os.Stderr, "This named Codex login is billed per use.")
		} else {
			fmt.Fprintln(os.Stderr, "API usage is billed separately. Sharing your account later can expose this key to teammates.", codexExecBilling)
		}
		if _, err = fmt.Fprint(os.Stderr, "OpenAI API key (input hidden) > "); err != nil {
			return err
		}
		raw, err = readHidden(fd)
		fmt.Fprintln(os.Stderr)
	} else {
		// Leave room for CRLF and one byte to detect a longer input.
		raw, err = io.ReadAll(io.LimitReader(in, protocol.MaxCodexAPIKeyBytes+3))
	}
	if err != nil {
		return errors.New("could not read the OpenAI API key from stdin")
	}
	key := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if err = protocol.ValidateCodexAPIKey(key); err != nil {
		return err
	}
	params.APIKey = key
	if err = c.Call(protocol.MethodAgentLoginAPIKey, params, nil); err != nil {
		if strings.Contains(err.Error(), key) {
			return errors.New("the server failed to save the Codex API key")
		}
		return err
	}
	if name != "" {
		_, err = fmt.Fprintf(out, named("Saved Codex API key for %s. Access is unverified. Start a session with cloudfield session --agent codex --login %s\n"), name, name)
		return err
	}
	_, err = fmt.Fprintln(out, "Codex API key saved. OpenAI has not verified it. Only a successful request using the saved key confirms access.", codexExecBilling)
	return err
}

func loginHint(agent protocol.AgentInfo) string {
	var hint string
	switch agent.Name {
	case "codex":
		if !agent.APIKeyLogin {
			return ""
		}
		return named("For an OpenAI API key instead of ChatGPT device sign-in, run cloudfield agent login codex --with-api-key (billed per use). ") + codexExecBilling
	case "claude":
		hint = "Use a Claude subscription, --console for Anthropic Console, or ANTHROPIC_API_KEY."
	case "pi", "omp":
		hint = "Use /login to choose a provider, or set ANTHROPIC_API_KEY or OPENAI_API_KEY."
	case "opencode":
		hint = "Pick a provider in opencode auth login, or set ANTHROPIC_API_KEY or OPENAI_API_KEY."
	case "copilot":
		hint = "Alternatively set COPILOT_GITHUB_TOKEN with Copilot Requests permission."
	case "cursor":
		hint = "Alternatively set CURSOR_API_KEY."
	case "gemini":
		hint = "Use Code Assist Standard or Enterprise, or a paid GEMINI_API_KEY."
	case "antigravity":
		hint = "For GEMINI_API_KEY, set \"modelProvider\":\"gemini\" in ~/.gemini/antigravity-cli/settings.json."
	default:
		return ""
	}
	return hint + "\nFor one workspace use cloudfield workspace env set --secret <NAME>. Anyone who can launch or message a session there can read it."
}
