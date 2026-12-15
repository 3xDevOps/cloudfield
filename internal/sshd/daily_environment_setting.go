package sshd

import (
	"encoding/json"
	"reflect"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/pelletier/go-toml/v2"
)

// cannotShow answers every change the Assistant cannot show on a card or
// make, whatever about the file is the reason, so the answer tells nothing
// of what the file holds.
func cannotShow() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: environmentMethod + ": the Assistant cannot show or make this change. " +
		"Each edit's old text must be found exactly once in a text file with LF line endings, and the change must alter the file, keep it within 1 MiB, " +
		"fit a card of 32 KiB or 600 lines, change no sign-in setting and show nothing shaped like a secret. Make this change yourself."}
}

// signInSettingChanged reports whether the home file at rel, going from
// before to after, adds, removes or alters a setting an agent reads to
// choose or make a sign-in, or cannot be read to tell.
func signInSettingChanged(rel string, before, after string) bool {
	switch rel {
	case memberhome.ClaudeSettingsPath:
		var from, to memberhome.ClaudeSettingsFile
		if unmarshalled(json.Unmarshal, before, &from) != nil || unmarshalled(json.Unmarshal, after, &to) != nil {
			return true
		}
		claude, _ := harness.Lookup("claude")
		keys := append(scheduler.SignInKeys("claude", domain.LaunchHeadless), claude.EnvPassthrough...)
		return from.APIKeyHelper != to.APIKeyHelper || slices.ContainsFunc(keys, func(k string) bool { return changed(from.Env, to.Env, k) })
	case memberhome.CodexConfigPath:
		var from, to map[string]any
		if unmarshalled(toml.Unmarshal, before, &from) != nil || unmarshalled(toml.Unmarshal, after, &to) != nil {
			return true
		}
		return slices.ContainsFunc(memberhome.CodexSignInKeys, func(k string) bool { return changed(from, to, k) })
	}
	return false
}

// unmarshalled decodes data, where an empty file sets nothing.
func unmarshalled(decode func([]byte, any) error, data string, v any) error {
	if data == "" {
		return nil
	}
	return decode([]byte(data), v)
}

func changed(from, to map[string]any, key string) bool {
	a, inFrom := from[key]
	b, inTo := to[key]
	return inFrom != inTo || !reflect.DeepEqual(a, b)
}
