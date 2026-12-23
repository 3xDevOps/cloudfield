package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/testhome"
)

func TestPrintLoginsInPriorityOrder(t *testing.T) {
	var out bytes.Buffer
	err := printLogins(&out, []loginUsage{
		{
			AgentLogin: protocol.AgentLogin{ID: "lgn-test1", Name: "work", Kind: "subscription", Plan: "max", Email: "ada@work.example.test", OrganizationID: "org-test1", OrganizationName: "Test Team", Automatic: true, Shared: true, UsageCredits: true, UsageLimit: 60, Position: 3},
			Usage:      &protocol.UsageProvider{Provider: "claude", Status: "stale", Error: "usage endpoint answered 429; showing the last read", Windows: []protocol.UsageWindow{{Label: "5h", UsedPercent: 12}, {Label: "7d", UsedPercent: 40.4}}},
			Sessions:   []string{"run-test1", "run-test2"},
		},
		{
			AgentLogin: protocol.AgentLogin{ID: "default", Name: "default", Kind: "subscription", Plan: "pro", Email: "ada@home.example.test", Automatic: true, Shared: false, Position: 0},
			UsageError: "account.usage: usage service not configured",
			Sessions:   []string{},
		},
		{
			AgentLogin: protocol.AgentLogin{ID: "lgn-test2", Name: "console", Kind: "console", Email: "ada@org.example.test", OrganizationID: "org-test2", PerUse: true, Automatic: false, Shared: true, Position: 5},
			Usage:      &protocol.UsageProvider{Provider: "claude", Status: "unavailable", Error: "no usage for a Console login"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `#  LOGIN    KIND          PLAN  EMAIL                  ORGANISATION  USAGE           AUTOMATIC  SHARES  CREDITS  LIMIT  BILLED   YOUR SESSIONS
1  work     subscription  max   ada@work.example.test  Test Team     5h 12%, 7d 40%  on         on      on       60%    -        2
2  default  subscription  pro   ada@home.example.test  -             not read        on         off     off      -      -        0
3  console  console       -     ada@org.example.test   org-test2     unavailable     off        on      off      -      per use  -
usage of login work: usage endpoint answered 429; showing the last read
usage of login default: account.usage: usage service not configured
usage of login console: no usage for a Console login
`
	if out.String() != want {
		t.Fatalf("printLogins =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestDescribeLoginNamesWhatTheSignInRecorded(t *testing.T) {
	for _, tc := range []struct {
		login protocol.AgentLogin
		want  string
	}{
		{protocol.AgentLogin{Name: "work", Kind: "subscription", Plan: "max", Email: "ada@work.example.test", OrganizationID: "org-test", OrganizationName: "Test Org"},
			"work: subscription, plan max, ada@work.example.test, organisation Test Org"},
		{protocol.AgentLogin{Name: "console", Kind: "console", Email: "ada@org.example.test", OrganizationID: "org-test", PerUse: true},
			"console: console, ada@org.example.test, organisation org-test, billed per use"},
		{protocol.AgentLogin{Name: "bare"}, "bare: kind unknown"},
	} {
		if got := describeLogin(tc.login); got != tc.want {
			t.Errorf("describeLogin(%+v) = %q, want %q", tc.login, got, tc.want)
		}
	}
}

func TestLoginIDResolvesTheCallersOwnLogin(t *testing.T) {
	logins := []protocol.AgentLogin{{ID: "default", Name: "default"}, {ID: "lgn-test1", Name: "work"}}
	if id, err := loginID(logins, "claude", "work"); err != nil || id != "lgn-test1" {
		t.Fatalf("loginID(work) = %q, %v", id, err)
	}
	if id, err := loginID(logins, "claude", "default"); err != nil || id != "default" {
		t.Fatalf("loginID(default) = %q, %v", id, err)
	}
	if id, err := loginID(logins, "claude", "lgn-test1"); err != nil || id != "lgn-test1" {
		t.Fatalf("loginID(an id) = %q, %v; want the id", id, err)
	}
	if _, err := loginID(logins, "claude", "personal"); err == nil || err.Error() != named(`you have no login named "personal"; cloudfield agent logins lists yours`) {
		t.Fatalf("loginID(personal) = %v; want the names it takes", err)
	}

	// Each login's name is the other's id: each is still reached by its id.
	crossed := []protocol.AgentLogin{{ID: "lgn-test2", Name: "lgn-test1"}, {ID: "default", Name: "default"}, {ID: "lgn-test1", Name: "lgn-test2"}}
	for value, want := range map[string]string{"lgn-test1": "lgn-test1", "lgn-test2": "lgn-test2", "default": "default"} {
		if id, err := loginID(crossed, "claude", value); err != nil || id != want {
			t.Errorf("loginID(%s) = %q, %v; want %s", value, id, err, want)
		}
	}
	renamed := []protocol.AgentLogin{{ID: "lgn-test2", Name: "lgn-test1"}, {ID: "default", Name: "default"}, {ID: "lgn-test1", Name: "work"}}
	for value, want := range map[string]string{"work": "lgn-test1", "lgn-test1": "lgn-test1", "lgn-test2": "lgn-test2", "default": "default"} {
		if id, err := loginID(renamed, "claude", value); err != nil || id != want {
			t.Errorf("loginID(%s) = %q, %v; want %s", value, id, err, want)
		}
	}
}

// unlinked points the CLI at an empty config directory, so a command that
// reaches the server fails with cli.ErrNotLinked instead of dialling one.
func unlinked(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(cli.ConfigDirEnv, dir)
	t.Setenv(envname.New(cli.ConfigDirEnv), dir)
}

func TestAgentLoginRefusesAnEmptyAs(t *testing.T) {
	unlinked(t)
	for _, args := range [][]string{{"claude", "--as="}, {"claude", "--as", ""}} {
		if err := agentLogin(args); err == nil || err.Error() != named("--as needs a name: cloudfield agent login claude --as <name>") {
			t.Errorf("agentLogin(%q) = %v; want the empty name refused before any sign-in", args, err)
		}
	}
}

func TestAgentLoginRefusesAddedLoginsOfAnotherAgentBeforeConnecting(t *testing.T) {
	unlinked(t)
	for _, args := range [][]string{{"pi", "--as", "work"}, {"pi", "--attach", "lgn-test1"}} {
		if err := agentLogin(args); err == nil || err.Error() != named("only Claude Code and Codex keep added logins, so pi has none; cloudfield agent login pi signs in its one login") {
			t.Errorf("agentLogin(%q) = %v; want the refusal before any connection", args, err)
		}
	}
}

// refusedTerminal opens no terminal: the server refuses it as the CLI's
// TerminalStream returns a refusal, and opened counts the attempts.
func refusedTerminal(opened *atomic.Int32, code int, message string) func() (*cli.TerminalStream, protocol.TerminalResponse, error) {
	return func() (*cli.TerminalStream, protocol.TerminalResponse, error) {
		opened.Add(1)
		return nil, protocol.TerminalResponse{Code: code, Error: message}, errors.New("cli: terminal: " + message)
	}
}

// addedWork is what the CLI prints for the unshared subscription login
// work the stand-in results add.
const addedWork = "added login work: subscription, plan max\n" +
	"Use for shares is off, as you last chose for a new login; turn it on with: cloudfield agent logins share work on\n"

func TestFollowSignInWaitsAfterALostTerminal(t *testing.T) {
	result := &fakeReply{result: protocol.AgentLogin{ID: "lgn-test1", Name: "work", Kind: "subscription", Plan: "max"}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginResult: result})
	var out, errOut bytes.Buffer
	lost := func() (*cli.TerminalStream, protocol.TerminalResponse, error) {
		return nil, protocol.TerminalResponse{}, errors.New("cli: write terminal header: EOF")
	}
	if err := followSignIn(&out, &errOut, c, "claude", "lgn-test1", lost, noRedial(t)); err != nil {
		t.Fatal(err)
	}
	if got, want := errOut.String(), "cli: write terminal header: EOF\nwaiting for the sign-in of login lgn-test1 to end; Ctrl-C stops waiting and leaves it running\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if got, want := out.String(), named(addedWork); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

func TestFollowSignInRefusesAnUnknownIDWithoutWaiting(t *testing.T) {
	const notRunning = "no sign-in of login lgn-test1 is running; check the login id the sign-in printed when it started"
	result := &fakeReply{result: protocol.AgentLogin{ID: "lgn-test1", Name: "work"}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginResult: result})
	var out, errOut bytes.Buffer
	var opened atomic.Int32
	err := followSignIn(&out, &errOut, c, "claude", "lgn-test1", refusedTerminal(&opened, protocol.CodeNotFound, notRunning), noRedial(t))
	if err == nil || err.Error() != notRunning {
		t.Errorf("followSignIn = %v; want the server's refusal alone", err)
	}
	if opened.Load() != 1 || out.Len() != 0 || errOut.Len() != 0 {
		t.Errorf("opened %d times, stdout %q, stderr %q; want one attempt and nothing else printed", opened.Load(), out.String(), errOut.String())
	}
}

func TestFollowSignInReportsASignInThatEndedOnce(t *testing.T) {
	result := &fakeReply{result: protocol.AgentLogin{ID: "lgn-test1", Name: "work", Kind: "subscription", Plan: "max"}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginResult: result})
	var out, errOut bytes.Buffer
	var opened atomic.Int32
	ended := refusedTerminal(&opened, protocol.CodeConflict, "the sign-in of login lgn-test1 has ended; add the login again")
	if err := followSignIn(&out, &errOut, c, "claude", "lgn-test1", ended, noRedial(t)); err != nil {
		t.Fatal(err)
	}
	if out.String() != named(addedWork) || errOut.Len() != 0 {
		t.Errorf("stdout %q, stderr %q; want the added login alone", out.String(), errOut.String())
	}

	result.err = &protocol.Error{Code: protocol.CodeInternal, Message: "the sign-in ended before Claude Code saved a login; nothing was added"}
	out.Reset()
	err := followSignIn(&out, &errOut, c, "claude", "lgn-test1", ended, noRedial(t))
	if err == nil || err.Error() != "rpc error -32603: the sign-in ended before Claude Code saved a login; nothing was added" {
		t.Errorf("followSignIn = %v; want the server's reason", err)
	}
	if out.Len() != 0 || errOut.Len() != 0 || opened.Load() != 2 {
		t.Errorf("opened %d times, stdout %q, stderr %q; want one attempt each and only the reason", opened.Load(), out.String(), errOut.String())
	}
}

func TestFollowSignInShowsAFailedStartOnce(t *testing.T) {
	const failed = "scheduler: start the sign-in of login lgn-test1: runtime: image e2e/fake not found"
	result := &fakeReply{err: &protocol.Error{Code: protocol.CodeInternal, Message: failed}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginResult: result})
	var out, errOut bytes.Buffer
	var opened atomic.Int32
	err := followSignIn(&out, &errOut, c, "claude", "lgn-test1", refusedTerminal(&opened, protocol.CodeInternal, failed), noRedial(t))
	if err == nil || err.Error() != "rpc error -32603: "+failed {
		t.Errorf("followSignIn = %v; want the failed start", err)
	}
	if opened.Load() != 1 || out.Len() != 0 || errOut.Len() != 0 {
		t.Errorf("opened %d times, stdout %q, stderr %q; want the failure shown once", opened.Load(), out.String(), errOut.String())
	}
}

func TestSignInEndedSaysHowToTurnOffAnAddedLoginsSwitches(t *testing.T) {
	for _, tc := range []struct {
		login protocol.AgentLogin
		want  string
	}{
		{protocol.AgentLogin{Name: "work", Kind: "subscription", Plan: "max", Email: "ada@work.example.test", Automatic: true, Shared: true},
			"added login work: subscription, plan max, ada@work.example.test\n" +
				named("Automatic is on: Cloudfield may start or move your sessions onto it; turn it off with: cloudfield agent logins auto work off\n") +
				named("Use for shares is on: teammates you share your account with can be served by it; turn it off with: cloudfield agent logins share work off\n")},
		{protocol.AgentLogin{Name: "my-console", Kind: "console", Email: "ada@org.example.test", PerUse: true, Automatic: true, Shared: true},
			"added login my-console: console, ada@org.example.test, billed per use\n" +
				named("Automatic is on: Cloudfield may start or move your sessions onto it, and those sessions are charged per use to it; turn it off with: cloudfield agent logins auto my-console off\n") +
				named("Use for shares is on: teammates you share your account with can be served by it, and those sessions are charged per use to it; turn it off with: cloudfield agent logins share my-console off\n")},
		{protocol.AgentLogin{Name: "my-console", Kind: "console", Email: "ada@org.example.test", PerUse: true, Automatic: true},
			"added login my-console: console, ada@org.example.test, billed per use\n" +
				named("Automatic is on: Cloudfield may start or move your sessions onto it, and those sessions are charged per use to it; turn it off with: cloudfield agent logins auto my-console off\n") +
				named("Use for shares is off, because a teammate's session on it would be charged per use to it; turn it on with: cloudfield agent logins share my-console on\n")},
		{protocol.AgentLogin{Name: "quiet", Kind: "subscription"},
			"added login quiet: subscription\n" +
				named("Use for shares is off, as you last chose for a new login; turn it on with: cloudfield agent logins share quiet on\n")},
	} {
		var out bytes.Buffer
		if err := signInEnded(&out, "claude", "lgn-test1", &tc.login, nil); err != nil {
			t.Fatal(err)
		}
		if out.String() != tc.want {
			t.Errorf("signInEnded(%+v) printed\n%s\nwant\n%s", tc.login, out.String(), tc.want)
		}
	}
}

// silentControl is a control channel that never answers, as a server whose
// sign-in has not ended does not answer agent.login.result.
func silentControl(t *testing.T) *protocol.Client {
	server, client := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, server) }()
	c := protocol.NewClient(client)
	t.Cleanup(func() { _ = c.Close(); _ = server.Close() })
	return c
}

func retryTimes(t *testing.T, pause, limit time.Duration) {
	oldPause, oldLimit := signInRetryPause, signInRetryLimit
	signInRetryPause, signInRetryLimit = pause, limit
	t.Cleanup(func() { signInRetryPause, signInRetryLimit = oldPause, oldLimit })
}

func TestFollowSignInRetriesASignInStillStarting(t *testing.T) {
	retryTimes(t, time.Millisecond, 30*time.Millisecond)
	var out, errOut bytes.Buffer
	var opened atomic.Int32
	starting := refusedTerminal(&opened, protocol.CodeConflict, "the sign-in of login lgn-test1 is starting; open its terminal again in a moment")
	err := followSignIn(&out, &errOut, silentControl(t), "claude", "lgn-test1", starting, noRedial(t))
	if err == nil || err.Error() != named("the sign-in of login lgn-test1 is still starting after 30ms; open its terminal again with:\n  cloudfield agent login claude --attach lgn-test1") {
		t.Errorf("followSignIn = %v; want the command to run again", err)
	}
	if got, want := errOut.String(), "the sign-in of login lgn-test1 is starting; open its terminal again in a moment\n"+
		"trying again every 1ms for up to 30ms; Ctrl-C stops trying and leaves the sign-in running\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if opened.Load() < 2 || out.Len() != 0 {
		t.Errorf("opened %d times, stdout %q; want it opened again", opened.Load(), out.String())
	}
}

// A first pause as long as the limit stands for one a slow timer stretched
// past it: the terminal is still opened again before the CLI gives up.
func TestFollowSignInRetriesOnceAfterAFirstPauseAsLongAsItsLimit(t *testing.T) {
	retryTimes(t, 20*time.Millisecond, 20*time.Millisecond)
	var out, errOut bytes.Buffer
	var opened atomic.Int32
	starting := refusedTerminal(&opened, protocol.CodeConflict, "the sign-in of login lgn-test1 is starting; open its terminal again in a moment")
	err := followSignIn(&out, &errOut, silentControl(t), "claude", "lgn-test1", starting, noRedial(t))
	if err == nil || !strings.HasPrefix(err.Error(), "the sign-in of login lgn-test1 is still starting after 20ms;") {
		t.Errorf("followSignIn = %v; want it to give up at the deadline", err)
	}
	if !strings.Contains(errOut.String(), "trying again every 20ms for up to 20ms;") {
		t.Errorf("stderr = %q, want it to say it tries again", errOut.String())
	}
	if opened.Load() != 2 {
		t.Errorf("opened %d times, want 2: the first, and one retry in the limit", opened.Load())
	}
}

func TestFollowSignInStopsRetryingAtItsDeadlineWhileAnOpenHangs(t *testing.T) {
	retryTimes(t, time.Millisecond, 50*time.Millisecond)
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	var opened atomic.Int32
	refused := refusedTerminal(&opened, protocol.CodeConflict, "the sign-in of login lgn-test1 is starting; open its terminal again in a moment")
	open := func() (*cli.TerminalStream, protocol.TerminalResponse, error) {
		if opened.Load() == 0 {
			return refused()
		}
		<-hang
		return nil, protocol.TerminalResponse{}, errors.New("cli: terminal: closed")
	}
	done := make(chan error, 1)
	go func() {
		var out, errOut bytes.Buffer
		done <- followSignIn(&out, &errOut, silentControl(t), "claude", "lgn-test1", open, noRedial(t))
	}()
	select {
	case err := <-done:
		if err == nil || !strings.HasPrefix(err.Error(), "the sign-in of login lgn-test1 is still starting after 50ms;") {
			t.Errorf("followSignIn = %v; want it to give up at the deadline", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("followSignIn waited on a hung open past its deadline")
	}
}

func TestAgentLoginTakesItsFlagsBeforeOrAfterTheAgent(t *testing.T) {
	unlinked(t)
	for _, args := range [][]string{{"claude", "--as", "work"}, {"--as", "work", "claude"}, {"--attach", "lgn-test1", "claude"}} {
		if err := agentLogin(args); !errors.Is(err, cli.ErrNotLinked) {
			t.Errorf("agentLogin(%q) = %v; want it parsed and on its way to the server", args, err)
		}
	}
	if err := agentLogin([]string{"--as", "work"}); err == nil || !strings.HasSuffix(err.Error(), named("usage: cloudfield agent login <name> [--console] [--as <login>]\n       cloudfield agent login codex --with-api-key [--replace]\n       cloudfield agent login codex --as <login> [--with-api-key] [--replace]\n       cloudfield agent login <name> --attach <login-id>")) {
		t.Errorf("agentLogin without an agent = %v; want the usage", err)
	}
}

// A super admin runs the server update on this machine; anyone else hands it
// to one, whose machine may have no cfd.
func TestServerUpdateRefusalNamesTheCommandForWhoRunsIt(t *testing.T) {
	if cli.SelfCommand() == "cloudfield" {
		t.Fatal("this binary is named cloudfield, so a command handed to a super admin cannot be told from one the caller runs")
	}
	for role, want := range map[string]string{
		"super_admin": cli.SelfCommand() + " server update",
		"member":      "cloudfield server update",
	} {
		info := protocol.ServerInfoResult{ServerVersion: "v0.9.0", Member: protocol.Member{Role: role}, Features: []string{protocol.FeatureWorkspaceAccess}}
		if err := requireLogins(info, "--as"); err == nil || !strings.HasSuffix(err.Error(), "; update the server with "+want) {
			t.Errorf("requireLogins for a %s = %v; want it to end with %q", role, err, want)
		}
	}
}

func TestAddedLoginSignInNeedsAServerThatKeepsLogins(t *testing.T) {
	agents := &fakeReply{result: protocol.AgentListResult{Agents: []protocol.AgentInfo{{Name: "claude", LoginCommand: "claude auth login", Installed: true}}}}
	old := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodServerInfo: {result: protocol.ServerInfoResult{ServerVersion: "v0.9.0", Features: []string{protocol.FeaturePermission}}},
		protocol.MethodAgentList:  agents,
	})
	for _, flag := range []string{"--as", "--attach"} {
		if _, _, err := loginAgent(old, "claude", flag); err == nil || err.Error() != flag+`: server v0.9.0 lacks the "logins" feature, so it keeps only the login in your home; update the server with cloudfield server update` {
			t.Errorf("loginAgent(%s) on a server without logins = %v; want the refusal before any terminal opens", flag, err)
		}
	}
	listOnly := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentList: agents})
	if agent, found, err := loginAgent(listOnly, "claude", ""); err != nil || !found || agent.Name != "claude" {
		t.Errorf("loginAgent of the default login = %+v, %v, %v; want the agent, read as before", agent, found, err)
	}
	current := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodServerInfo: {result: protocol.ServerInfoResult{ServerVersion: "v0.10.0", Features: []string{protocol.FeatureLogins}}},
		protocol.MethodAgentList:  agents,
	})
	if _, found, err := loginAgent(current, "claude", "--attach"); err != nil || !found {
		t.Errorf("loginAgent(--attach) on a server with logins = %v, %v", found, err)
	}
}

// --as on a server where no added login can run stops with the server's
// reason, read from agent.login.list before any terminal advice or sign-in;
// --attach and the default login do not read it.
func TestAddedLoginSignInStopsOnTheServersRefusal(t *testing.T) {
	const reason = "only Claude Code keeps added logins: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login"
	agents := &fakeReply{result: protocol.AgentListResult{Agents: []protocol.AgentInfo{{Name: "claude", LoginCommand: "claude auth login", Installed: true}}}}
	info := &fakeReply{result: protocol.ServerInfoResult{ServerVersion: "v0.10.0", Features: []string{protocol.FeatureLogins}}}
	refusing := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodServerInfo:     info,
		protocol.MethodAgentList:      agents,
		protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{Agent: "claude", ShareNew: true, AddedRefused: reason}},
	})
	if _, _, err := loginAgent(refusing, "claude", "--as"); err == nil || err.Error() != reason {
		t.Errorf("loginAgent(--as) on a server that refuses added logins = %v; want %q", err, reason)
	}
	allowing := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodServerInfo:     info,
		protocol.MethodAgentList:      agents,
		protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{Agent: "claude", ShareNew: true}},
	})
	if _, found, err := loginAgent(allowing, "claude", "--as"); err != nil || !found {
		t.Errorf("loginAgent(--as) on a server that runs added logins = %v, %v", found, err)
	}
	unlisted := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodServerInfo: info, protocol.MethodAgentList: agents})
	if _, found, err := loginAgent(unlisted, "claude", "--attach"); err != nil || !found {
		t.Errorf("loginAgent(--attach) read agent.login.list: %v, %v", found, err)
	}
	if _, found, err := loginAgent(unlisted, "claude", ""); err != nil || !found {
		t.Errorf("loginAgent of the default login read agent.login.list: %v, %v", found, err)
	}
}

// A sign-in of Claude Code's signed-in default login stops on the server's
// refusal while sessions use it. A signed-out or missing default login,
// another agent and a server without agent.login.check are not stopped.
func TestDefaultSignInStopsOnTheServersCheck(t *testing.T) {
	const refusal = "your default login is in use by your sessions run-test000001 (they hold it until they end and their sandboxes are removed), and signing it in again rewrites the files they sign in with; sign it in again once no session uses it"
	found, missing := true, false
	healthy := protocol.AgentInfo{Name: "claude", LoginCommand: "claude auth login", Installed: true, LoginFound: &found}
	refusing := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAgentLoginCheck: {err: &protocol.Error{Code: protocol.CodeConflict, Message: refusal}},
	})
	if err := checkDefaultSignIn(refusing, healthy); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Errorf("checkDefaultSignIn with sessions on the default login = %v; want the server's words %q", err, refusal)
	}
	signedOut := healthy
	signedOut.LoginProblem = "~/.claude/.credentials.json: the sign-in expired"
	codex := protocol.AgentInfo{Name: "codex", LoginCommand: "codex login", Installed: true, LoginFound: &found}
	for _, agent := range []protocol.AgentInfo{signedOut, {Name: "claude", LoginCommand: "claude auth login", Installed: true, LoginFound: &missing}, codex} {
		if err := checkDefaultSignIn(refusing, agent); err != nil {
			t.Errorf("checkDefaultSignIn(%+v) = %v; want no check", agent, err)
		}
	}
	allowing := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginCheck: {result: struct{}{}}})
	if err := checkDefaultSignIn(allowing, healthy); err != nil {
		t.Errorf("checkDefaultSignIn with no session on the default login = %v", err)
	}
	older := fakeControlMethods(t, map[string]*fakeReply{})
	if err := checkDefaultSignIn(older, healthy); err != nil {
		t.Errorf("checkDefaultSignIn on a server without agent.login.check = %v; want no check", err)
	}
}

func TestAddRefusedNamesTheRunningSignInsAttachLine(t *testing.T) {
	const ends = "that sign-in ends by itself about 15 minutes after its terminal opened, or 10 minutes after it was started if none did; "
	for _, tc := range []struct{ message, want string }{
		{`the sign-in of login "work" (lgn-test1) is still running; finish it first`,
			"rpc error -32003: the sign-in of login \"work\" (lgn-test1) is still running; finish it first\n" + ends +
				named("to finish it sooner, return to it with:\n  cloudfield agent login claude --attach lgn-test1")},
		{`the sign-in of login "lgn-old" (lgn-test2) is still running; finish it first`,
			"rpc error -32003: the sign-in of login \"lgn-old\" (lgn-test2) is still running; finish it first\n" + ends +
				named("to finish it sooner, return to it with:\n  cloudfield agent login claude --attach lgn-test2")},
		{`the sign-in of login "work" is still running; finish it first`,
			"rpc error -32003: the sign-in of login \"work\" is still running; finish it first\n" + ends +
				named("to finish it sooner, run the cloudfield agent login claude --attach <login-id> line it printed when it started")},
	} {
		err := addRefused(&protocol.Error{Code: protocol.CodeConflict, Message: tc.message}, "claude")
		if err == nil || err.Error() != tc.want {
			t.Errorf("addRefused(%q) =\n%v\nwant\n%s", tc.message, err, tc.want)
		}
	}
}

// lateResult answers agent.login.result with login once release closes, as
// a server does when a sign-in that is ending saves its login.
func lateResult(t *testing.T, release <-chan struct{}, login protocol.AgentLogin) *protocol.Client {
	server, client := net.Pipe()
	go func() {
		defer server.Close() //nolint:errcheck
		line, err := protocol.ReadLine(bufio.NewReader(server))
		if err != nil {
			return
		}
		var req protocol.Request
		if json.Unmarshal(line, &req) != nil {
			return
		}
		<-release
		resp := protocol.Response{JSONRPC: "2.0", ID: req.ID}
		resp.Result, _ = json.Marshal(login)
		out, _ := json.Marshal(resp)
		_, _ = server.Write(append(out, '\n'))
		_, _ = io.Copy(io.Discard, server)
	}()
	c := protocol.NewClient(client)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestFollowSignInWaitsForASignInThatIsEnding(t *testing.T) {
	retryTimes(t, time.Millisecond, time.Minute)
	// Another unavailable refusal keeps the server's words.
	for refusal, shown := range map[string]string{
		"ptyhost: terminal ended":          "the sign-in's terminal ended",
		"ptyhost: no terminal for session": "ptyhost: no terminal for session",
	} {
		release := make(chan struct{})
		c := lateResult(t, release, protocol.AgentLogin{ID: "lgn-test1", Name: "work", Kind: "subscription", Plan: "max"})
		time.AfterFunc(100*time.Millisecond, func() { close(release) })
		var out, errOut bytes.Buffer
		var opened atomic.Int32
		ending := refusedTerminal(&opened, protocol.CodeUnavailable, refusal)
		if err := followSignIn(&out, &errOut, c, "claude", "lgn-test1", ending, noRedial(t)); err != nil {
			t.Fatalf("followSignIn = %v; want it to wait for the result", err)
		}
		if got, want := errOut.String(), shown+"\nwaiting for the sign-in of login lgn-test1 to end; Ctrl-C stops waiting and leaves it running\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if out.String() != named(addedWork) || opened.Load() != 1 {
			t.Errorf("opened %d times, stdout %q; want the added login after one open", opened.Load(), out.String())
		}
	}
}

// TestFollowSignInAsksAgainOnANewConnectionAfterALostOne is a sign-in that
// ended while its connection went: the result call fails with EOF, and a
// new connection collects the login the server kept for it.
func TestFollowSignInAsksAgainOnANewConnectionAfterALostOne(t *testing.T) {
	result := &fakeReply{result: protocol.AgentLogin{ID: "lgn-test1", Name: "work", Kind: "subscription", Plan: "max"}}
	var dialed atomic.Int32
	redial := redialTo(fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginResult: result}), &dialed)
	var out, errOut bytes.Buffer
	lost := func() (*cli.TerminalStream, protocol.TerminalResponse, error) {
		return nil, protocol.TerminalResponse{}, errors.New("cli: terminal: EOF")
	}
	if err := followSignIn(&out, &errOut, lostControl(t), "claude", "lgn-test1", lost, redial); err != nil {
		t.Fatalf("followSignIn = %v; want the login the new connection collected", err)
	}
	if got, want := out.String(), named(addedWork); got != want || dialed.Load() != 1 {
		t.Errorf("stdout = %q after %d new connections, want %q after 1", got, dialed.Load(), want)
	}
	if got := string(result.params()); got != `{"agent":"claude","login_id":"lgn-test1"}` {
		t.Errorf("agent.login.result params = %s", got)
	}
	if got, want := errOut.String(), "cli: terminal: EOF\nwaiting for the sign-in of login lgn-test1 to end; Ctrl-C stops waiting and leaves it running\n"+
		askingAgain("30s"); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

// TestFollowSignInNamesTheAttachCommandWhileASignInRuns is a connection
// lost while the sign-in still waits for its code: the CLI names the
// --attach command at once, and the new connection, which would answer
// only when the sign-in ends, is closed at the limit.
func TestFollowSignInNamesTheAttachCommandWhileASignInRuns(t *testing.T) {
	old := signInAskAgainLimit
	signInAskAgainLimit = 50 * time.Millisecond
	t.Cleanup(func() { signInAskAgainLimit = old })
	running := silentControl(t)
	var dialed atomic.Int32
	var out, errOut bytes.Buffer
	ended := func() (*cli.TerminalStream, protocol.TerminalResponse, error) {
		return nil, protocol.TerminalResponse{}, errors.New("cli: terminal: EOF")
	}
	done := make(chan error, 1)
	go func() {
		done <- followSignIn(&out, &errOut, lostControl(t), "claude", "lgn-test1", ended, redialTo(running, &dialed))
	}()
	select {
	case err := <-done:
		want := "protocol: read response: EOF; asking again on a new connection: no result after 50ms\n" +
			"the sign-in of login lgn-test1 may still be running on the server; return to it with:\n" +
			named("  cloudfield agent login claude --attach lgn-test1")
		if err == nil || err.Error() != want {
			t.Errorf("followSignIn = %v; want %q", err, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("followSignIn waited past its limit for a sign-in still running")
	}
	if got := errOut.String(); !strings.HasSuffix(got, askingAgain("50ms")) {
		t.Errorf("stderr = %q; want the --attach command before asking again", got)
	}
	if err := running.Call(protocol.MethodAgentLoginResult, nil, nil); err == nil || dialed.Load() != 1 || out.Len() != 0 {
		t.Errorf("new connection after the limit: call = %v, dialed %d, stdout %q; want it closed after one dial and nothing added", err, dialed.Load(), out.String())
	}
}

// TestFollowSignInStopsAskingAgainAtTheLimitWhileTheDialHangs is a new
// connection that blocks before a socket opens, as on an edge link whose
// lock another client holds: the limit still ends the asking.
func TestFollowSignInStopsAskingAgainAtTheLimitWhileTheDialHangs(t *testing.T) {
	old := signInAskAgainLimit
	signInAskAgainLimit = 50 * time.Millisecond
	t.Cleanup(func() { signInAskAgainLimit = old })
	var dialed atomic.Int32
	redial := redialTo(silentControl(t), &dialed)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	hung := func(ctx context.Context) (*protocol.Client, error) {
		<-release
		return redial(ctx)
	}
	var out, errOut bytes.Buffer
	lost := func() (*cli.TerminalStream, protocol.TerminalResponse, error) {
		return nil, protocol.TerminalResponse{}, errors.New("cli: terminal: EOF")
	}
	done := make(chan error, 1)
	go func() {
		done <- followSignIn(&out, &errOut, lostControl(t), "claude", "lgn-test1", lost, hung)
	}()
	select {
	case err := <-done:
		if err == nil || !strings.HasPrefix(err.Error(), "protocol: read response: EOF; asking again on a new connection: no result after 50ms\n") {
			t.Errorf("followSignIn = %v; want both failures at the limit", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("followSignIn waited past its limit on a dial that hangs")
	}
}

// TestFollowSignInAsksAgainAfterARefusedTerminalLostItsResult is --attach
// to a sign-in that ended, on a connection that went before its result
// arrived.
func TestFollowSignInAsksAgainAfterARefusedTerminalLostItsResult(t *testing.T) {
	retryTimes(t, time.Minute, time.Minute)
	result := &fakeReply{result: protocol.AgentLogin{ID: "lgn-test1", Name: "work", Kind: "subscription", Plan: "max"}}
	var dialed atomic.Int32
	redial := redialTo(fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginResult: result}), &dialed)
	var out, errOut bytes.Buffer
	var opened atomic.Int32
	ended := refusedTerminal(&opened, protocol.CodeConflict, "the sign-in of login lgn-test1 has ended; add the login again")
	if err := followSignIn(&out, &errOut, lostControl(t), "claude", "lgn-test1", ended, redial); err != nil {
		t.Fatalf("followSignIn = %v; want the login the new connection collected", err)
	}
	if out.String() != named(addedWork) || dialed.Load() != 1 || opened.Load() != 1 {
		t.Errorf("stdout %q after %d opens and %d new connections; want the added login after one of each", out.String(), opened.Load(), dialed.Load())
	}
}

// TestRedialerDialsTheServerTheSignInOpenedOn is a sign-in on one server
// while another shell links to another: asking again goes to the first.
func TestRedialerDialsTheServerTheSignInOpenedOn(t *testing.T) {
	home := testhome.Isolate(t)
	t.Setenv("SSH_AUTH_SOCK", filepath.Join(home, "no-agent.sock"))
	opened, relinked := closedAddr(t), closedAddr(t)
	if err := cli.Save(cli.Config{Addr: relinked}); err != nil {
		t.Fatal(err)
	}
	_, err := redialer(cli.Config{Addr: opened})(t.Context())
	if err == nil || !strings.Contains(err.Error(), "cli: dial "+opened+":") {
		t.Errorf("redialer = %v; want a dial to %s, the server the sign-in opened on", err, opened)
	}
}

// noRedial fails a test whose sign-in should not ask for its result on a
// new connection.
func noRedial(t *testing.T) func(context.Context) (*protocol.Client, error) {
	return func(context.Context) (*protocol.Client, error) {
		t.Error("asked for the result on a new connection")
		return nil, errors.New("no new connection in this test")
	}
}

// lostControl is a control channel whose connection goes after the server
// reads the first request, so that call fails with EOF.
func lostControl(t *testing.T) *protocol.Client {
	server, client := net.Pipe()
	go func() {
		_, _ = protocol.ReadLine(bufio.NewReader(server))
		_ = server.Close()
	}()
	c := protocol.NewClient(client)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// redialTo stands in for a new connection to a fresh control channel,
// which closes when the asking ends, as redialer's does.
func redialTo(fresh *protocol.Client, dialed *atomic.Int32) func(context.Context) (*protocol.Client, error) {
	return func(ctx context.Context) (*protocol.Client, error) {
		dialed.Add(1)
		context.AfterFunc(ctx, func() { _ = fresh.Close() })
		return fresh, nil
	}
}

// askingAgain is what the CLI prints before it asks for lgn-test1's
// result on a new connection: it does not know yet whether the sign-in
// ended, so it names the --attach command without claiming either.
func askingAgain(limit string) string {
	return "protocol: read response: EOF\n" +
		"the connection went before the result of login lgn-test1 arrived; asking for it on a new connection for up to " + limit + "; Ctrl-C stops asking\n" +
		named("return to the sign-in with: cloudfield agent login claude --attach lgn-test1\n")
}

// closedAddr is a local address nothing listens on.
func closedAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func TestSessionRefusesAFlagItWouldNotUse(t *testing.T) {
	unlinked(t)
	const templateOnly = "--template launches a saved definition: drop the task prompt, --agent, --model, --effort, --permission, --permission-prompts, --account, --login, --cached-base, --fallback, --no-fallback, --repo, --children, --linear-issue, --branch, --machine, and --idempotency-key"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"a task", "--agent", "claude", "--login="}, named("--login needs a name: cloudfield agent logins lists yours")},
		{[]string{"a task", "--agent", "codex", "--login="}, named("--login needs a name: cloudfield agent logins codex lists yours")},
		{[]string{"a task", "--agent", "claude", "--login", ""}, named("--login needs a name: cloudfield agent logins lists yours")},
		{[]string{"--template", "nightly", "--login="}, named("--login needs a name: cloudfield agent logins lists yours")},
		{[]string{"a task", "--agent", "claude", "--permission-prompts="}, "--permission-prompts must be ask or allow"},
		{[]string{"a task", "--agent", "claude", "--permission-prompts", ""}, "--permission-prompts must be ask or allow"},
		{[]string{"--template", "daily", "task", "--permission-prompts", "ask"}, templateOnly},
		{[]string{"--template", "daily", "--permission-prompts="}, templateOnly},
		{[]string{"--template", "nightly", "task", "--login", "work"},
			named(`--login comes after "task", where cloudfield session reads no more flags, so it would be ignored; give it before "task"`)},
		{[]string{"a task", "--agent", "claude", "--", "--login=work"},
			named(`--login=work comes after "--", where cloudfield session reads no more flags, so it would be ignored; give it before "--"`)},
	} {
		if err := runRun(tc.args); err == nil || err.Error() != tc.want {
			t.Errorf("cloudfield session %q = %v; want %q before any connection", tc.args, err, tc.want)
		}
	}
}

func TestSessionReadsNoFlagInATaskAfterTheDashes(t *testing.T) {
	unlinked(t)
	for _, args := range [][]string{
		{"--agent", "claude", "--", "--login=x is broken"},
		{"--agent", "claude", "--", "--login"},
	} {
		if err := runRun(args); !errors.Is(err, cli.ErrNotLinked) {
			t.Errorf("cloudfield session %q = %v; want the task launched as given", args, err)
		}
	}
}

func TestLaunchLoginSendsAnIDAsGiven(t *testing.T) {
	noList := fakeControlMethods(t, map[string]*fakeReply{})
	for _, tc := range []struct{ agent, account, value string }{
		{"codex", "", "default"},
		{"claude", "", "default"},
		{"claude", "", "lgn-gone1"},
		{"claude", "m-ada", "lgn-gone1"},
		{"claude", "m-bo", "work"},
	} {
		if id, err := launchLogin(noList, "m-ada", tc.agent, tc.account, tc.value); err != nil || id != tc.value {
			t.Errorf("launchLogin(%+v) = %q, %v; want it sent as given without agent.login.list", tc, id, err)
		}
	}
	list := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{
		Agent: "claude", Logins: []protocol.AgentLogin{{ID: "default", Name: "default"}, {ID: "lgn-test1", Name: "work"}},
	}}})
	if id, err := launchLogin(list, "m-ada", "claude", "m-ada", "work"); err != nil || id != "lgn-test1" {
		t.Errorf("launchLogin(work) = %q, %v; want its id", id, err)
	}
	if _, err := launchLogin(list, "m-ada", "claude", "", "nope"); err == nil || err.Error() != named(`--login: you have no login named "nope"; cloudfield agent logins lists yours`) {
		t.Errorf("launchLogin(nope) = %v", err)
	}
}

func TestNamedCodexLoginGuidance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	want := named("cloudfield agent logins codex")
	help, err := captureStdout(t, func() error { return dispatch([]string{"session", "--help"}) })
	if err != nil || !strings.Contains(help, want) || !strings.Contains(help, "Codex uses your default") {
		t.Errorf("session --help must describe explicit Codex selection: %v", err)
	}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodServerInfo:     {result: protocol.ServerInfoResult{Features: []string{protocol.FeatureLogins, protocol.FeatureCodexLogins}}},
		protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{Agent: "codex"}},
	})
	if _, err := launchLogin(c, "m-ada", "codex", "", "missing"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("missing login: %v", err)
	}
	if err := removeLoginOf(c, nil, "codex", "missing", true, nil, nil); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("missing login on remove: %v", err)
	}
}

func TestPrintedSignInCommandsQuoteTheirValues(t *testing.T) {
	if got, want := signInCommand("cfd", "claude", "--as", "two words"), "cfd agent login claude --as 'two words'"; got != want {
		t.Errorf("signInCommand = %q, want %q", got, want)
	}
	if got, want := attachCommand("cfd", "claude", "lgn-test1;true"), "cfd agent login claude --attach 'lgn-test1;true'"; got != want {
		t.Errorf("attachCommand = %q, want %q", got, want)
	}
	unlinked(t)
	for args, want := range map[string]string{
		"two words|--as=":            named("--as needs a name: cloudfield agent login 'two words' --as <name>"),
		"two words|--attach=":        named("--attach needs the login id cloudfield agent login 'two words' --as printed"),
		"two words|--as=work":        named("only Claude Code and Codex keep added logins, so two words has none; cloudfield agent login 'two words' signs in its one login"),
		"claude;true|--attach=lgn-x": named("only Claude Code and Codex keep added logins, so claude;true has none; cloudfield agent login 'claude;true' signs in its one login"),
	} {
		if err := agentLogin(strings.Split(args, "|")); err == nil || err.Error() != want {
			t.Errorf("agentLogin(%q) = %v; want %q", args, err, want)
		}
	}
}

func TestAgentLoginRefusesADashBeforeConnecting(t *testing.T) {
	unlinked(t)
	for _, args := range [][]string{{"claude", "--"}, {"-"}, {"--", "claude"}} {
		if err := agentLogin(args); err == nil || err.Error() != named("usage: cloudfield agent login <name> [--console] [--as <login>]\n       cloudfield agent login codex --with-api-key [--replace]\n       cloudfield agent login codex --as <login> [--with-api-key] [--replace]\n       cloudfield agent login <name> --attach <login-id>") {
			t.Errorf("agentLogin(%q) = %v; want the usage, as before --as", args, err)
		}
	}
}

func TestReadLoginsListsYourSessionsOnEachLogin(t *testing.T) {
	runs := &fakeReply{result: protocol.RunListResult{Runs: []protocol.Run{
		{ID: "run-default", Harness: "claude", MemberID: "m-ada", AccountMemberID: "m-ada"},
		{ID: "run-work", Harness: "claude", MemberID: "m-ada", AccountMemberID: "m-ada", AccountLogin: "lgn-test1", AccountLoginName: "work"},
		{ID: "run-bo", Harness: "claude", MemberID: "m-ada", AccountMemberID: "m-bo"},
		{ID: "run-codex", Harness: "codex", MemberID: "m-ada", AccountMemberID: "m-ada"},
	}}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{Agent: "claude", Logins: []protocol.AgentLogin{
			{ID: "lgn-test1", Name: "work"}, {ID: "default", Name: "default"}, {ID: "lgn-test2", Name: "idle"},
		}}},
		protocol.MethodServerInfo:   {result: protocol.ServerInfoResult{Member: protocol.Member{ID: "m-ada"}}},
		protocol.MethodRunList:      runs,
		protocol.MethodAccountUsage: {result: protocol.AccountUsageResult{}},
	})
	var errOut bytes.Buffer
	logins, err := readLogins(c, "claude", &errOut)
	if err != nil || errOut.Len() != 0 {
		t.Fatalf("readLogins = %v, stderr %q", err, errOut.String())
	}
	got := map[string][]string{}
	for _, l := range logins {
		got[l.ID] = l.Sessions
	}
	want := map[string][]string{"lgn-test1": {"run-work"}, "default": {"run-default"}, "lgn-test2": {}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sessions per login = %v, want %v", got, want)
	}
	if got, want := string(runs.params()), `{"member_id":"m-ada","active_only":true}`; got != want {
		t.Errorf("run.list params = %s, want %s: your sessions that have not ended", got, want)
	}
}

func TestReadLoginsListsLoginsWhoseSessionsCouldNotBeRead(t *testing.T) {
	usage := &fakeReply{result: protocol.AccountUsageResult{Providers: []protocol.UsageProvider{{Provider: "claude", Status: "ok", Windows: []protocol.UsageWindow{{Label: "5h", UsedPercent: 12}}}}}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{Agent: "claude", Logins: []protocol.AgentLogin{
			{ID: "default", Name: "default"}, {ID: "lgn-test1", Name: "work"},
		}}},
		protocol.MethodServerInfo:   {result: protocol.ServerInfoResult{Member: protocol.Member{ID: "m-ada"}}},
		protocol.MethodRunList:      {err: &protocol.Error{Code: protocol.CodeInternal, Message: "run.list: database is locked"}},
		protocol.MethodAccountUsage: usage,
	})
	var errOut bytes.Buffer
	logins, err := readLogins(c, "claude", &errOut)
	if err != nil {
		t.Fatalf("readLogins = %v; want the logins without their sessions", err)
	}
	if got, want := errOut.String(), "your sessions on each login could not be read: run.list: database is locked\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	var out bytes.Buffer
	if err := printLogins(&out, logins); err != nil {
		t.Fatal(err)
	}
	want := `#  LOGIN    KIND  PLAN  EMAIL  ORGANISATION  USAGE   AUTOMATIC  SHARES  CREDITS  LIMIT  BILLED  YOUR SESSIONS
1  default  -     -     -      -             5h 12%  off        off     off      -      -       -
2  work     -     -     -      -             5h 12%  off        off     off      -      -       -
`
	if out.String() != want {
		t.Errorf("printLogins =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestReadLoginsKeepsTheServersWordsForAnUnreadUsage(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{Agent: "claude", Logins: []protocol.AgentLogin{{ID: "default", Name: "default"}}}},
		protocol.MethodServerInfo:     {result: protocol.ServerInfoResult{Member: protocol.Member{ID: "m-ada"}}},
		protocol.MethodRunList:        {result: protocol.RunListResult{}},
		protocol.MethodAccountUsage:   {err: &protocol.Error{Code: protocol.CodeUnavailable, Message: "account.usage: usage service not configured"}},
	})
	logins, err := readLogins(c, "claude", io.Discard)
	if err != nil || len(logins) != 1 || logins[0].UsageError != "account.usage: usage service not configured" {
		t.Fatalf("readLogins = %+v, %v; want the usage refusal without its code", logins, err)
	}
}

func TestLandedLinesSayWhereALaunchStarted(t *testing.T) {
	ada := protocol.Run{MemberID: "m-ada", AccountMemberID: "m-ada"}
	onLogin := func(r protocol.Run, id, name string, perUse bool) protocol.Run {
		r.AccountLogin, r.AccountLoginName, r.AccountLoginPerUse = id, name, perUse
		return r
	}
	onBo := ada
	onBo.AccountMemberID, onBo.RequestedAccountMemberID = "m-bo", "m-ada"
	skipped := []protocol.SkippedAccount{{AccountMemberID: "m-cy", Error: "your access to the account could not be checked"}, {Error: "the fallback accounts could not be listed"}}
	names := map[string]string{"m-bo": "Bo", "m-cy": "Cy"}
	for _, tc := range []struct {
		name  string
		res   protocol.RunLaunchResult
		named string
		want  []string
	}{
		{"named and started there by name", protocol.RunLaunchResult{Run: onLogin(ada, "lgn-test1", "work", false)}, "work", nil},
		{"named and started there by id", protocol.RunLaunchResult{Run: onLogin(ada, "lgn-test1", "work", false)}, "lgn-test1", nil},
		{"named default and started there", protocol.RunLaunchResult{Run: ada}, "default", nil},
		{"named, moved to default", protocol.RunLaunchResult{Run: ada}, "work", []string{"started on your login default, not work"}},
		{"named default, moved to a login billed per use", protocol.RunLaunchResult{Run: onLogin(ada, "lgn-test2", "console", true)}, "default",
			[]string{"started on your login console, not default; billed per use"}},
		{"named, moved to a teammate", protocol.RunLaunchResult{Run: onBo, SkippedFallbackAccounts: skipped}, "work", []string{
			"started on Bo's account, login default, not work",
			"left out Cy's account: your access to the account could not be checked",
			"the fallback accounts could not be listed",
		}},
		{"unnamed", protocol.RunLaunchResult{Run: onBo, SkippedFallbackAccounts: skipped}, "", nil},
		{"unnamed, billed per use", protocol.RunLaunchResult{Run: onLogin(ada, "lgn-test2", "console", true)}, "",
			[]string{"started on your login console; billed per use"}},
	} {
		got := landedLines(tc.res, tc.named, func(id string) string { return nameOrID(names, id) })
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: landedLines = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAgentLoginOfAnAddedLoginOpensNoTerminalOnAServerWithoutLogins(t *testing.T) {
	asked := fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodServerInfo: {result: protocol.ServerInfoResult{ServerVersion: "v0.9.0", Features: []string{protocol.FeaturePermission}}},
		protocol.MethodAgentList: {result: protocol.AgentListResult{Agents: []protocol.AgentInfo{
			{Name: "claude", LoginCommand: "claude auth login", Installed: true},
		}}},
	})
	for _, args := range [][]string{{"claude", "--as", "x"}, {"claude", "--attach", "lgn-x"}} {
		want := args[1] + `: server v0.9.0 lacks the "logins" feature, so it keeps only the login in your home; update the server with cloudfield server update`
		if err := agentLogin(args); err == nil || err.Error() != want {
			t.Errorf("cloudfield agent login %q = %v; want %q", args, err, want)
		}
	}
	if got := asked(); !reflect.DeepEqual(got, []string{protocol.SubsystemControl, protocol.SubsystemControl}) {
		t.Errorf("subsystems opened = %q; want the control channel only", got)
	}
}

func TestRemoveLoginAsksBeforeRemoving(t *testing.T) {
	logins := []protocol.AgentLogin{{ID: "default", Name: "default"}, {ID: "lgn-test1", Name: "work", Kind: "subscription", Plan: "max", Email: "ada@work.example.test"}}
	const asked = "login work: subscription, plan max, ada@work.example.test\n" +
		"Removing it deletes its files from Cloudfield and does not sign it out at Anthropic; Cloudfield refuses while a session is on it. Remove? [y/N]: "
	const removed = "removed login work and its files from Cloudfield; this does not sign it out at Anthropic\n"
	for _, tc := range []struct {
		answer  string
		yes     bool
		out     string
		err     string
		removes bool
	}{
		{answer: "\n", out: asked, err: named("cloudfield agent logins remove: nothing was removed")},
		{answer: "y\n", out: asked + removed, removes: true},
		{yes: true, out: removed, removes: true},
	} {
		remove := &fakeReply{}
		c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginRemove: remove})
		var out bytes.Buffer
		err := removeLoginOf(c, logins, "claude", "work", tc.yes, strings.NewReader(tc.answer), &out)
		if (err == nil) != (tc.err == "") || (err != nil && err.Error() != tc.err) {
			t.Errorf("answer %q, --yes %v: err = %v, want %q", tc.answer, tc.yes, err, tc.err)
		}
		if out.String() != tc.out {
			t.Errorf("answer %q, --yes %v: printed %q, want %q", tc.answer, tc.yes, out.String(), tc.out)
		}
		if got := remove.params() != nil; got != tc.removes {
			t.Errorf("answer %q, --yes %v: removed %v, want %v", tc.answer, tc.yes, got, tc.removes)
		}
	}
}

func TestRemoveLoginWithoutATerminalNeedsYes(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = null
	t.Cleanup(func() { os.Stdin = stdin; _ = null.Close() })
	err = removeLogin([]string{"work"})
	if err == nil || err.Error() != named("--yes is required because cloudfield agent logins remove deletes the login's files from Cloudfield: cloudfield agent logins remove work --yes") {
		t.Fatalf("removeLogin without a terminal = %v; want --yes asked for before connecting", err)
	}
}

// A lone --yes names no login, and the default login is the server's to
// refuse: neither is asked about.
func TestRemoveLoginAsksOnlyAboutALoginItCanRemove(t *testing.T) {
	if err := removeLogin([]string{"--yes"}); err == nil || err.Error() != named("usage: cloudfield agent logins remove <login> [--agent codex] [--yes]") {
		t.Fatalf("removeLogin --yes = %v; want the usage", err)
	}
	remove := &fakeReply{}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodAgentLoginRemove: remove})
	var out bytes.Buffer
	if err := removeLoginOf(c, []protocol.AgentLogin{{ID: "default", Name: "default"}}, "claude", "default", false, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "[y/N]") || remove.params() == nil {
		t.Fatalf("removing the default login printed %q and called the server %v; want no question and the server asked", out.String(), remove.params() != nil)
	}
}

func TestAgentLoginsLimit(t *testing.T) {
	set := &fakeReply{result: struct{}{}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodAgentLoginList:       {result: protocol.AgentLoginListResult{Agent: "claude", Logins: []protocol.AgentLogin{{ID: "default", Name: "default"}, {ID: "lgn-work000000", Name: "work", Kind: "subscription"}}}},
		protocol.MethodAgentLoginUsageLimit: set,
	})
	limit := func(args ...string) (string, error) {
		return captureStdout(t, func() error { return agentLogins(append([]string{"limit"}, args...)) })
	}
	for _, tc := range []struct{ value, sent, out string }{
		{"60", `{"agent":"claude","login_id":"lgn-work000000","usage_limit":60}`,
			"login work: once its 5 hour or 7 day usage reads 60% or more, Cloudfield passes it over when another login has usage left; a session already running there keeps going\n"},
		{"100", `{"agent":"claude","login_id":"lgn-work000000","usage_limit":100}`,
			"login work: no usage limit; sessions start on it until its plan limit\n"},
	} {
		out, err := limit("work", tc.value)
		if err != nil || out != tc.out || string(set.params()) != tc.sent {
			t.Errorf("limit work %s = %q, %v, sent %s; want %q, sent %s", tc.value, out, err, set.params(), tc.out, tc.sent)
		}
	}
	usage := named("usage: cloudfield agent logins limit <login> <percent>, from 5 to 100 in steps of 5")
	for _, args := range [][]string{nil, {"work"}, {"work", "most"}, {"work", "60%"}, {"work", "60", "now"}} {
		if _, err := limit(args...); err == nil || err.Error() != usage {
			t.Errorf("limit %q = %v; want %q", args, err, usage)
		}
	}
	for _, tc := range []struct {
		refusal *protocol.Error
		want    string
	}{
		{&protocol.Error{Code: protocol.CodeInvalidParams, Message: "usage_limit is a percent from 5 to 100, in steps of 5"}, "usage_limit is a percent from 5 to 100, in steps of 5"},
		{&protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + protocol.MethodAgentLoginUsageLimit}, "the server is older than this CLI"},
	} {
		set.mu.Lock()
		set.err = tc.refusal
		set.mu.Unlock()
		if _, err := limit("work", "62"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("a refused limit = %v; want %q", err, tc.want)
		}
	}
}

func TestAgentLoginsCredits(t *testing.T) {
	set := &fakeReply{result: struct{}{}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodAgentLoginList:         {result: protocol.AgentLoginListResult{Agent: "claude", Logins: []protocol.AgentLogin{{ID: "default", Name: "default"}, {ID: "lgn-work000000", Name: "work"}}}},
		protocol.MethodAgentLoginUsageCredits: set,
	})
	credits := func(args ...string) (string, error) {
		return captureStdout(t, func() error { return agentLogins(append([]string{"credits"}, args...)) })
	}
	for _, tc := range []struct{ value, sent, out string }{
		{"on", `{"agent":"claude","login_id":"lgn-work000000","usage_credits":true}`,
			"login work: at its plan limit Cloudfield keeps choosing it, and its sessions spend the account's usage credits; turn those on for the account at claude.ai, Settings > Usage\n"},
		{"off", `{"agent":"claude","login_id":"lgn-work000000","usage_credits":false}`,
			"login work: at its plan limit Cloudfield passes it over when another login has usage left\n"},
	} {
		out, err := credits("work", tc.value)
		if err != nil || out != tc.out || string(set.params()) != tc.sent {
			t.Errorf("credits work %s = %q, %v, sent %s; want %q, sent %s", tc.value, out, err, set.params(), tc.out, tc.sent)
		}
	}
	usage := named("usage: cloudfield agent logins credits <login> on|off")
	for _, args := range [][]string{nil, {"work"}, {"work", "yes"}, {"work", "on", "now"}} {
		if _, err := credits(args...); err == nil || err.Error() != usage {
			t.Errorf("credits %q = %v; want %q", args, err, usage)
		}
	}
	set.mu.Lock()
	set.err = &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + protocol.MethodAgentLoginUsageCredits}
	set.mu.Unlock()
	if _, err := credits("work", "on"); err == nil || !strings.Contains(err.Error(), "the server is older than this CLI") {
		t.Errorf("credits against an older server = %v; want it to say the server is older", err)
	}
}

// Usage credits are spent only at the plan limit, which a lower usage limit
// keeps a login from being chosen at, so each command says what the other
// setting makes of its own.
func TestTheUsageLimitAndCreditsCommandsSayHowTheyMeet(t *testing.T) {
	for _, tc := range []struct {
		name  string
		work  protocol.AgentLogin
		args  []string
		wants string
	}{
		{"credits on below 100", protocol.AgentLogin{Kind: "subscription", UsageLimit: 60}, []string{"credits", "work", "on"},
			named("login work: usage credits are on, but have no effect until they are on for the account at claude.ai, Settings > Usage, and its usage limit is back at 100%: cloudfield agent logins limit work 100\n")},
		{"credits off below 100", protocol.AgentLogin{Kind: "subscription", UsageCredits: true, UsageLimit: 60}, []string{"credits", "work", "off"},
			"login work: at its plan limit Cloudfield passes it over when another login has usage left\n"},
		{"100 with credits on", protocol.AgentLogin{Kind: "subscription", UsageCredits: true, UsageLimit: 60}, []string{"limit", "work", "100"},
			"login work: no usage limit; at its plan limit Cloudfield keeps choosing it, and its sessions spend the account's usage credits; turn those on for the account at claude.ai, Settings > Usage\n"},
		{"100 with credits on, billed per use", protocol.AgentLogin{Kind: "console", PerUse: true, UsageCredits: true, UsageLimit: 60}, []string{"limit", "work", "100"},
			named("login work: its usage limit is cleared; its usage credits switch is still on and does nothing on a login billed per use: cloudfield agent logins credits work off\n")},
		{"100 with credits on, no sign-in", protocol.AgentLogin{UsageCredits: true, UsageLimit: 60}, []string{"limit", "work", "100"},
			named("login work: its usage limit is cleared; its usage credits switch is still on and does nothing without a Claude subscription sign-in: cloudfield agent logins credits work off\n")},
		{"100 with credits off, billed per use", protocol.AgentLogin{Kind: "console", PerUse: true, UsageLimit: 60}, []string{"limit", "work", "100"},
			"login work: its usage limit is cleared\n"},
		{"below 100 with credits on", protocol.AgentLogin{Kind: "subscription", UsageCredits: true, UsageLimit: 100}, []string{"limit", "work", "60"},
			"login work: once its 5 hour or 7 day usage reads 60% or more, Cloudfield passes it over when another login has usage left, and does not keep choosing it to spend usage credits; a session already running there keeps going\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.work.ID, tc.work.Name = "lgn-work000000", "work"
			fakeLinkedServer(t, map[string]*fakeReply{
				protocol.MethodAgentLoginList:         {result: protocol.AgentLoginListResult{Agent: "claude", Logins: []protocol.AgentLogin{{ID: "default", Name: "default", UsageLimit: 100}, tc.work}}},
				protocol.MethodAgentLoginUsageCredits: {result: struct{}{}},
				protocol.MethodAgentLoginUsageLimit:   {result: struct{}{}},
			})
			out, err := captureStdout(t, func() error { return agentLogins(tc.args) })
			if err != nil || out != tc.wants {
				t.Errorf("agent logins %v = %q, %v; want %q", tc.args, out, err, tc.wants)
			}
		})
	}
}

// Without a terminal, --console names the Console command and every command
// printed to run again keeps it, while --attach names no command, as the
// sign-in it returns to may run either. An agent whose listing has no
// Console sign-in, another agent or an older server's Claude Code, is
// refused with that reason, and --attach refuses --console.
func TestAgentLoginConsolePrintsAndRefusesWithoutATerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = null
	t.Cleanup(func() { os.Stdin = stdin; _ = null.Close() })
	if err := agentLogin([]string{"claude", "--console", "--attach", "lgn-x"}); err == nil || err.Error() != "--attach returns to a sign-in that already runs the command it started with; leave out --console" {
		t.Errorf("--console with --attach = %v; want it refused", err)
	}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodServerInfo: {result: protocol.ServerInfoResult{ServerVersion: "v0.10.0", Features: []string{protocol.FeatureLogins, protocol.FeatureCodexLogins}}},
		protocol.MethodAgentList: {result: protocol.AgentListResult{Agents: []protocol.AgentInfo{
			{Name: "claude", LoginCommand: "claude auth login", ConsoleLoginCommand: "claude auth login --console", LoginKind: "interactive", Installed: true},
			{Name: "codex", LoginCommand: "codex login --device-auth", LoginKind: "device", Installed: true},
		}}},
		protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{Agent: "claude", ShareNew: true}},
	})
	if cli.SelfCommand() == "cloudfield" {
		t.Fatal("this binary is named cloudfield, so a command handed to the human cannot be told from one the caller runs")
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"claude", "--console"}, "claude signs in with claude auth login --console, which needs typed input, so it needs a terminal. The human runs this in their own terminal:\n  cloudfield agent login claude --console\n"},
		{[]string{"claude", "--as", "work", "--console"}, "claude signs in with claude auth login --console, which needs typed input, so it needs a terminal. The human runs this in their own terminal:\n  cloudfield agent login claude --as work --console"},
		{[]string{"claude", "--attach", "lgn-x"}, "the sign-in of login lgn-x needs typed input, so it needs a terminal. The human runs this in their own terminal:\n  cloudfield agent login claude --attach lgn-x"},
		{[]string{"codex", "--as", "work"}, "to see the Codex device code, run this command in a terminal\n  cloudfield agent login codex --as work"},
		{[]string{"codex", "--as", "work", "--replace"}, "to see the Codex device code, run this command in a terminal\n  cloudfield agent login codex --as work --replace"},
		{[]string{"codex", "--attach", "lgn-x"}, "to see the Codex device code, run this command in a terminal\n  cloudfield agent login codex --attach lgn-x"},
		{[]string{"codex", "--console"}, "--console: the server lists no Anthropic Console sign-in for codex (agent.list gives no console_login_command): only Claude Code has one, and a server older than this CLI lists none; an admin updates it with cloudfield server update"},
	} {
		if err := agentLogin(tc.args); err == nil || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("cloudfield agent login %q = %v; want %q", tc.args, err, tc.want)
		}
	}
	claude := protocol.AgentInfo{Name: "claude", LoginCommand: "claude auth login", ConsoleLoginCommand: "claude auth login --console"}
	for _, tc := range []struct {
		agent   protocol.AgentInfo
		console bool
		want    string
	}{
		{claude, false, "claude auth login signs in with a Claude subscription; add --console to sign in with an Anthropic Console account (API usage billing) instead\n"},
		{claude, true, ""},
		{protocol.AgentInfo{Name: "codex", LoginCommand: "codex login --device-auth"}, false, ""},
	} {
		var out bytes.Buffer
		if err := subscriptionNote(&out, tc.agent, tc.console); err != nil || out.String() != tc.want {
			t.Errorf("subscriptionNote(%s, console %v) = %q, %v; want %q", tc.agent.Name, tc.console, out.String(), err, tc.want)
		}
	}
}

// On a terminal, an added login's agent.login.add carries the Console
// choice. Only a sign-in without the Console says it signs in with a
// subscription. TestIntegrationAgentLoginDefaultOwnTab covers the default
// login's Console command.
func TestSignInOnTerminalRunsTheChosenSignIn(t *testing.T) {
	refused := &protocol.Error{Code: protocol.CodeInvalidState, Message: "test: refused"}
	add := &fakeReply{err: refused}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodAgentLoginAdd: add})
	claude := protocol.AgentInfo{Name: "claude", LoginCommand: "claude auth login", ConsoleLoginCommand: "claude auth login --console"}
	note := "claude auth login signs in with a Claude subscription; add --console to sign in with an Anthropic Console account (API usage billing) instead\n"
	for _, console := range []bool{true, false} {
		var out bytes.Buffer
		if err := signInOnTerminal(&out, claude, "work", console); err == nil || !strings.Contains(err.Error(), "test: refused") {
			t.Fatalf("adding a login, console %v = %v; want the server's refusal", console, err)
		}
		var params protocol.AgentLoginAddParams
		if err := json.Unmarshal(add.params(), &params); err != nil || params.Console != console || params.Name != "work" {
			t.Errorf("agent.login.add, console %v = %s, %v; want console %v", console, add.params(), err, console)
		}
		if want := map[bool]string{false: note}[console]; out.String() != want {
			t.Errorf("adding a login, console %v printed %q; want %q", console, out.String(), want)
		}
	}
}

// Returning to a sign-in names the command the server says it runs, and
// none once the server no longer lists it.
func TestAttachLineNamesTheRunningSignInsCommand(t *testing.T) {
	claude := protocol.AgentInfo{Name: "claude", LoginCommand: "claude auth login", ConsoleLoginCommand: "claude auth login --console"}
	for _, tc := range []struct {
		running *protocol.AgentLoginSignIn
		want    string
	}{
		{&protocol.AgentLoginSignIn{LoginID: "lgn-x", Console: true}, "returning to the sign-in of login lgn-x: claude auth login --console runs in a sandbox of its own; follow its prompts\n"},
		{&protocol.AgentLoginSignIn{LoginID: "lgn-x"}, "returning to the sign-in of login lgn-x: claude auth login runs in a sandbox of its own; follow its prompts\n"},
		{&protocol.AgentLoginSignIn{LoginID: "lgn-other", Console: true}, "returning to the sign-in of login lgn-x, which runs in a sandbox of its own; follow its prompts\n"},
		{nil, "returning to the sign-in of login lgn-x, which runs in a sandbox of its own; follow its prompts\n"},
	} {
		if got := attachLine(claude, "lgn-x", tc.running); got != tc.want {
			t.Errorf("attachLine(%+v) = %q; want %q", tc.running, got, tc.want)
		}
	}
}

func TestLoginsHelpEndsWithTheGuide(t *testing.T) {
	for path, guide := range map[string]string{"agent login": "sign-in-from-the-dashboard", "agent logins": "several-logins"} {
		out, err := captureStdout(t, func() error { return dispatch(append(strings.Fields(path), "--help")) })
		if err != nil || !strings.HasSuffix(out, "\nGuide: docs/agents.md#"+guide+"\n") {
			t.Errorf("cloudfield %s --help = %q, %v; want it to end with the guide", path, out, err)
		}
	}
}
