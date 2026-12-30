//go:build integration && linux

package server

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
)

func BenchmarkDatabaseCommit(b *testing.B) {
	for _, durable := range []bool{false, true} {
		b.Run(fmt.Sprintf("durable=%t", durable), func(b *testing.B) {
			s, err := New(b.Context(), Config{DataDir: b.TempDir(), Runtime: workspaceDeletionRuntime{}, DurableCommits: durable})
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			m := &domain.Member{DisplayName: "test", Role: domain.RoleViewer}
			if err := s.db.CreateMember(b.Context(), m); err != nil {
				b.Fatal(err)
			}
			names := []string{"first", "second"}
			i := 0
			for b.Loop() {
				if err := s.db.UpdateMemberDisplayName(b.Context(), m.ID, names[i]); err != nil {
					b.Fatal(err)
				}
				i = 1 - i
			}
		})
	}
}

// Run with -benchtime=100x. The parent owns the acknowledgement stream.
// SIGKILL leaves the WAL and terminal recording exactly as the writer left them.
func BenchmarkControllerRestart(b *testing.B) {
	count := 0
	for b.Loop() {
		count += checkControllerRestart(b, 6+count%7)
	}
	b.ReportMetric(float64(count), "acks")
}

func TestDurableControllerRestart(t *testing.T) {
	checkControllerRestart(t, 6)
}

func checkControllerRestart(t testing.TB, stopAfter int) int {
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestControllerWriter$", "--", dir)
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if startErr := cmd.Start(); startErr != nil {
		t.Fatal(startErr)
	}
	scan := bufio.NewScanner(pipe)
	var acks []string
	var killed bool
	for scan.Scan() {
		line := scan.Text()
		if !strings.HasPrefix(line, "ack ") {
			t.Log(line)
			continue
		}
		acks = append(acks, line)
		if !killed && len(acks) >= stopAfter {
			if killErr := cmd.Process.Kill(); killErr != nil {
				t.Fatal(killErr)
			}
			killed = true
		}
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	if !killed || scan.Err() != nil || !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("writer exit %v, reading acknowledgements: %v", err, scan.Err())
	}
	s, err := New(t.Context(), Config{DataDir: dir, Runtime: workspaceDeletionRuntime{}, DurableCommits: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	win, err := s.pty.Replay("writer")
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(win.Reader)
	_ = win.Reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	var expected strings.Builder
	for _, line := range acks {
		parts := strings.Fields(line)
		switch parts[1] {
		case "member":
			m, err := s.db.GetMember(t.Context(), domain.MemberID(parts[2]))
			if err != nil || m.DisplayName != parts[3] {
				t.Fatalf("%s missing after restart: %v", line, err)
			}
		case "event":
			e, err := s.log.Get(t.Context(), parts[2])
			if err != nil || e.RunID != "writer" || e.Type != events.TypeRunTitle {
				t.Fatalf("%s missing after restart: %v", line, err)
			}
		case "terminal":
			expected.WriteString(parts[2] + "\r\n")
		default:
			t.Fatalf("unexpected acknowledgement %q", line)
		}
	}
	if !strings.HasPrefix(string(out), expected.String()) {
		t.Fatalf("terminal got %q, want prefix %q", out, expected.String())
	}
	return len(acks)
}

func TestControllerWriter(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		t.Skip("writer subprocess")
	}
	s, err := New(t.Context(), Config{DataDir: os.Args[len(os.Args)-1], Runtime: workspaceDeletionRuntime{}, DurableCommits: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	att := new(standInTerminal)
	att.inR, att.in = io.Pipe()
	att.out, att.outW = io.Pipe()
	if startSessionErr := s.pty.StartSession(t.Context(), ptyhost.RunSession("writer"), att); startSessionErr != nil {
		t.Fatal(startSessionErr)
	}
	tap, err := s.pty.TapOutput("writer")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tap.Close() }()
	r := bufio.NewReader(tap)
	for i := 0; ; i++ {
		label := fmt.Sprintf("write-%d", i)
		m := &domain.Member{DisplayName: label, TailnetLogin: label + "@example.test", Role: domain.RoleViewer}
		if err := s.db.CreateMember(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		fmt.Println("ack member", m.ID, label)
		e, err := s.bus.Publish(t.Context(), events.Event{WorkspaceID: "test", RunID: "writer", Payload: events.RunTitlePayload{Title: label}})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("ack event", e.ID)
		if _, err = io.WriteString(att.outW, label+"\r\n"); err != nil {
			t.Fatal(err)
		}
		if got, err := r.ReadString('\n'); err != nil || got != label+"\r\n" {
			t.Fatalf("terminal: %q, %v", got, err)
		}
		fmt.Println("ack terminal", label)
	}
}
