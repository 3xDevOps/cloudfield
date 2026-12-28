// Command agent serves the acpmock agent on stdio in place of a real ACP
// adapter. Its one argument names the fixture: claude (the default) or codex.
// It writes a timing line to stderr at every session/new, as Claude Code's
// adapter does.
// ACP_MOCK_BALLAST_MIB makes it hold that many mebibytes, as a real agent's
// process holds memory. ACP_MOCK_SESSION_NEW_MS makes it take that many
// milliseconds to answer session/new, as a real agent takes time to.
// A file named .acp-mock-lost in $HOME when it starts makes it fail every
// session/resume and session/load, as an agent does whose conversation
// files are gone.
// Run as claude-agent-acp --cli or omp --mode=rpc it answers side questions.
// With --assistant it plays the scripted assistant (acpmock.Fixture.Assistant),
// with the script in acpmock.ScriptFile beside the binary, if there is one.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
)

var ballast []byte

func main() {
	name := "claude"
	switch filepath.Base(os.Args[0]) {
	case "claude":
		if slices.Contains(os.Args, "--input-format") {
			acpmock.ServeSideQuestions(os.Stdin, os.Stdout)
		}
		return
	case "pi-acp", "codex-acp":
		// Play the default adapter fixture under the shipped name.
	case "pi":
		if slices.Contains(os.Args, "--version") {
			fmt.Println("1.10.0")
		} else if slices.Contains(os.Args, "rpc") {
			acpmock.ServePiSideQuestion(os.Stdin, os.Stdout)
		}
		return
	case "agy":
		if !slices.Contains(os.Args, "--version") {
			terminal()
		}
		return
	case "claude-agent-acp":
		if slices.Contains(os.Args, "--cli") {
			acpmock.ServeSideQuestions(os.Stdin, os.Stdout)
			return
		}
	case "omp":
		if slices.Contains(os.Args, "--version") {
			fmt.Println("omp/19.5.1")
			return
		}
		if slices.Contains(os.Args, "--mode=rpc") {
			acpmock.ServeOMPSideQuestion(os.Stdin, os.Stdout)
			return
		}
		if !slices.Contains(os.Args, "acp") {
			if slices.Contains(os.Args, "--auto-approve") {
				terminal()
			}
			return
		}
	default:
		if len(os.Args) > 1 && os.Args[1] != "--assistant" {
			name = os.Args[1]
		}
	}
	fix, err := acpmock.Load(name)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fix.Assistant = slices.Contains(os.Args[1:], "--assistant")
	if fix.Assistant {
		if fix.Script, err = loadScript(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	fix.Timing = os.Stderr
	if ms, _ := strconv.Atoi(os.Getenv("ACP_MOCK_SESSION_NEW_MS")); ms > 0 {
		fix.SessionNewDelay = time.Duration(ms) * time.Millisecond
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".acp-mock-lost")); err == nil {
		fix.LoseSessions = new(atomic.Bool)
		fix.LoseSessions.Store(true)
	}
	if mib, _ := strconv.Atoi(os.Getenv("ACP_MOCK_BALLAST_MIB")); mib > 0 {
		ballast = make([]byte, mib<<20)
		for i := 0; i < len(ballast); i += 4096 {
			ballast[i] = 1
		}
	}
	acpmock.New(fix).Serve(os.Stdin, os.Stdout)
}

func loadScript() ([]acpmock.ScriptEntry, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("acp-mock: find own binary: %w", err)
	}
	return acpmock.LoadScript(filepath.Join(filepath.Dir(self), acpmock.ScriptFile))
}

func terminal() {
	fmt.Println("Ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
}
