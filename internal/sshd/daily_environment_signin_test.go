package sshd

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const madeUpSignIn = "made-up-sign-in-0123"

// homeFile writes a made-up file at rel in member's home.
func homeFile(t *testing.T, homes *memberhome.Manager, member domain.MemberID, rel, content string) {
	t.Helper()
	home, err := homes.Path(member)
	if err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(home, filepath.FromSlash(rel))
	if err = os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func defineAgent(t *testing.T, e *testEnv, name, def string) {
	t.Helper()
	if err := e.db.UpsertHarnessDefinition(t.Context(), &store.HarnessDefinition{MemberID: e.member.ID, Name: name, Definition: []byte(def)}); err != nil {
		t.Fatal(err)
	}
}

// refusedUnread checks a config_write of rel by agent is refused as a
// sign-in with edits that match nothing: an answer naming the edit would
// mean the file was read.
func refusedUnread(t *testing.T, e *testEnv, agent, rel string) {
	t.Helper()
	_, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentConfigWrite, Agent: agent, Path: rel,
		Edits: []protocol.DailyEdit{{Old: "text in no file", New: "x"}}})
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "is where a sign-in is kept") || strings.Contains(perr.Message, madeUpSignIn) {
		t.Errorf("config_write of %s %s = %+v, want refused as a sign-in before any read", agent, rel, perr)
	}
}

// TestDailyConfigSignInPlaceOfEveryAgentRefused: every place the home or
// a shipped agent keeps a sign-in, and every file below one, is refused
// before it is read.
func TestDailyConfigSignInPlaceOfEveryAgentRefused(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	defineAgent(t, e, "homecfg", `{"Name":"homecfg","Executable":"homecfg","TUIArgs":["homecfg"],"HeadlessArgs":["homecfg"],"ProfileRoot":"/root"}`)
	places := []string{memberhome.AnthropicProfileDir}
	for _, p := range memberhome.HomeCredentialPaths() {
		places = append(places, strings.TrimSuffix(p, "/"))
	}
	for _, prof := range harness.Profiles() {
		logins, _ := prof.LoginPaths()
		places = append(places, logins...)
		places = append(places, prof.PinnedLogins...)
		if ac := prof.AccountConfig; ac != nil {
			places = append(places, path.Join(ac.Dir, path.Base(ac.File)), ac.Legacy)
		}
	}
	for _, place := range places {
		if place == "" {
			continue
		}
		below := place + "/made-up.json"
		homeFile(t, homes, e.member.ID, below, madeUpSignIn)
		refusedUnread(t, e, "homecfg", place)
		refusedUnread(t, e, "homecfg", below)
	}
}

// TestDailyConfigRegisteredAgentSignInRefused: a credential path of the
// member's own agent is refused by place, a file and a folder, when the
// card is made and when it runs.
func TestDailyConfigRegisteredAgentSignInRefused(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	defineAgent(t, e, "mine", `{"Name":"mine","Executable":"mine","TUIArgs":["mine"],"HeadlessArgs":["mine"],"ProfileRoot":"/root/.mine","CredentialPaths":["/root/.mine/session","/root/.mine/tokens"]}`)
	homeFile(t, homes, e.member.ID, ".mine/session", madeUpSignIn)
	homeFile(t, homes, e.member.ID, ".mine/tokens/a.json", madeUpSignIn)
	refusedUnread(t, e, "mine", "session")
	refusedUnread(t, e, "mine", "tokens/a.json")

	homeFile(t, homes, e.member.ID, ".mine/keep.md", "notes\n")
	card := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentConfigWrite, Agent: "mine", Path: "keep.md",
		Edits: []protocol.DailyEdit{{Old: "notes", New: "more notes"}}})
	defineAgent(t, e, "mine", `{"Name":"mine","Executable":"mine","TUIArgs":["mine"],"HeadlessArgs":["mine"],"ProfileRoot":"/root/.mine","CredentialPaths":["/root/.mine/keep.md"]}`)
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr == nil || !strings.Contains(perr.Message, "is where a sign-in is kept") {
		t.Fatalf("edit of a file that became a sign-in before the run = %+v, want refused", perr)
	}
}

// TestDailyAgentRegisterOverlapsAnotherDefinitionRefused: a new
// definition's folders may not overlap another definition's config
// folder or sign-in, nor a place the home keeps a sign-in, when the card
// is made and when it runs.
func TestDailyAgentRegisterOverlapsAnotherDefinitionRefused(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	defineAgent(t, e, "mine", `{"Name":"mine","Executable":"mine","TUIArgs":["mine"],"HeadlessArgs":["mine"],"ProfileRoot":"/root/.mine","CredentialPaths":["/root/.mine/session"],"DenyNames":["session"]}`)
	define := func(name, root string) protocol.DailyEnvironmentParams {
		return protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentAgentRegister, Definition: &protocol.AgentDefinition{
			Name: name, Executable: name, TUIArgs: []string{name}, HeadlessArgs: []string{name}, ProfileRoot: root}}
	}
	for _, root := range []string{"/root/.mine", "/root/.mine/sub", "/root/.config/anthropic", "/root/.claude/.config.json"} {
		if _, perr := envCard(t, e, e.member.ID, define("other", root)); perr == nil || !strings.Contains(perr.Message, "profile_root overlaps where") {
			t.Errorf("profile_root %s = %+v, want refused", root, perr)
		}
	}
	if _, perr := envCard(t, e, e.member.ID, define("mine", "/root/.mine")); perr != nil {
		t.Errorf("replacing mine with its own folder = %+v", perr)
	}
	card := mustEnvCard(t, e, define("other", "/root/.other"))
	defineAgent(t, e, "third", `{"Name":"third","Executable":"third","TUIArgs":["third"],"HeadlessArgs":["third"],"ProfileRoot":"/root/.other/third"}`)
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr == nil || !strings.Contains(perr.Message, "profile_root overlaps where") {
		t.Fatalf("definition run after an overlapping one was registered = %+v, want refused", perr)
	}
}

// TestDailyEditRefusalsAreFixedSentences: an edit that cannot be made is
// refused in a sentence that says nothing of the file's content.
func TestDailyEditRefusalsAreFixedSentences(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	configFile(t, homes, e.member.ID, "settings.json", "aaa\n")
	edit := func(old, next string) *protocol.Error {
		_, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentConfigWrite, Agent: "claude", Path: "settings.json",
			Edits: []protocol.DailyEdit{{Old: old, New: next}}})
		return perr
	}
	missing, repeated := edit("zzz", "x"), edit("a", "b")
	if missing == nil || repeated == nil || missing.Message != repeated.Message || strings.ContainsAny(missing.Message, "0123456789"[2:]) {
		t.Fatalf("edit of absent text = %+v, of text found 3 times = %+v; want one fixed sentence", missing, repeated)
	}
	if same := edit("aaa", "aaa"); same == nil || strings.Contains(same.Message, "aaa") {
		t.Fatalf("edit that changes nothing = %+v", same)
	}
}
