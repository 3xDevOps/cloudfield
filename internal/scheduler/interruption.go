package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const consoleRetention = 7 * 24 * time.Hour

type interruptionRecord struct {
	Run domain.RunID `json:"run"`
	protocol.Interruption
}

func (s *Scheduler) interruptionDir() string {
	return filepath.Join(s.cfg.StateDir, "interruptions")
}

func diagnosticID(run domain.RunID) bool {
	id := string(run)
	return filepath.IsLocal(id) && filepath.Base(id) == id && id != "."
}

// A session keeps its last interruption until deletion. The VM's console
// has its own clock: stopping just the agent neither replaces nor renews it.
func (s *Scheduler) recordInterruption(run domain.RunID, f runtime.Failure) error {
	if !diagnosticID(run) {
		return os.ErrInvalid
	}
	s.interruptionMu.Lock()
	defer s.interruptionMu.Unlock()
	dir := s.interruptionDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	now := s.cfg.Now().UTC()
	data, err := json.Marshal(interruptionRecord{Run: run, Interruption: protocol.Interruption{
		At: now.Format(time.RFC3339), Reason: f.Reason, Evidence: f.Evidence,
	}})
	if err != nil {
		return err
	}
	base := filepath.Join(dir, string(run))
	var consoleErr error
	if f.Console != nil && s.sessionVMs() {
		// Even an empty or failed capture supersedes the previous VM.
		consoleErr = unlinkDiagnostic(base + ".console")
		if consoleErr == nil && len(f.Console) != 0 {
			tail := f.Console[max(0, len(f.Console)-runtime.ConsoleTailBytes):]
			header := now.Add(consoleRetention).Format(time.RFC3339) + string(run) + "\n"
			consoleErr = writeDiagnostic(base+".console", []byte(header), tail)
		}
	}
	return errors.Join(consoleErr, writeDiagnostic(base+".json", data))
}

func unlinkDiagnostic(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// interruptionMu protects the temporary file, including from the sweep
// that removes any left behind by a server stop.
func writeDiagnostic(path string, parts ...[]byte) error {
	tmp := path + ".new"
	if err := unlinkDiagnostic(tmp); err != nil {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	for _, p := range parts {
		if _, err = f.Write(p); err != nil {
			break
		}
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// LastInterruption reads only the notice and, for the owner, the console's
// header. A missing or unreadable notice must not hide the session itself.
func (s *Scheduler) LastInterruption(run domain.RunID, owner bool) *protocol.Interruption {
	if !diagnosticID(run) {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(s.interruptionDir(), string(run)+".json"))
	var record interruptionRecord
	if err != nil || json.Unmarshal(data, &record) != nil || record.Run != run {
		return nil
	}
	record.ConsoleUntil = ""
	if owner && s.sessionVMs() {
		if f, until, err := s.openConsole(run); err == nil {
			record.ConsoleUntil = until
			_ = f.Close()
		}
	}
	return &record.Interruption
}

// openConsole checks the fixed-width UTC deadline and exact session ID
// before reading any guest output. Expiry applies even between sweeps.
func (s *Scheduler) openConsole(run domain.RunID) (*os.File, string, error) {
	f, err := os.Open(filepath.Join(s.interruptionDir(), string(run)+".console"))
	if err != nil {
		return nil, "", err
	}
	const width = len("2006-01-02T15:04:05Z")
	header := make([]byte, width+len(run)+1)
	if _, err = io.ReadFull(f, header); err != nil {
		_ = f.Close()
		return nil, "", err
	}
	until := string(header[:width])
	deadline, err := time.Parse(time.RFC3339, until)
	if err != nil || string(header[width:]) != string(run)+"\n" || !s.cfg.Now().Before(deadline) {
		_ = f.Close()
		return nil, "", os.ErrNotExist
	}
	return f, until, nil
}

// RunConsole reads only a stopped VM's retained tail, never a live VM.
func (s *Scheduler) RunConsole(run domain.RunID) ([]byte, error) {
	if !diagnosticID(run) || !s.sessionVMs() {
		return nil, os.ErrNotExist
	}
	f, _, err := s.openConsole(run)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, runtime.ConsoleTailBytes))
}

func (s *Scheduler) removeInterruption(run domain.RunID) error {
	if !diagnosticID(run) {
		return os.ErrInvalid
	}
	s.interruptionMu.Lock()
	defer s.interruptionMu.Unlock()
	base := filepath.Join(s.interruptionDir(), string(run))
	return errors.Join(unlinkDiagnostic(base+".json"), unlinkDiagnostic(base+".console"),
		unlinkDiagnostic(base+".json.new"), unlinkDiagnostic(base+".console.new"))
}

func (s *Scheduler) sweepConsoles(ctx context.Context) {
	dir := s.interruptionDir()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		slog.Warn("scheduler: list retained consoles", "error", err)
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		if e.Type().IsRegular() && (strings.HasSuffix(e.Name(), ".console") || strings.HasSuffix(e.Name(), ".new")) {
			if err := s.expireConsole(e.Name()); err != nil {
				slog.Warn("scheduler: expire retained console", "error", err)
			}
		}
	}
}

func (s *Scheduler) expireConsole(name string) error {
	// Check under the same lock as replacement so a sweep can never
	// unlink a newer VM's console in place of an expired one.
	s.interruptionMu.Lock()
	defer s.interruptionMu.Unlock()
	if id, ok := strings.CutSuffix(name, ".console"); ok {
		f, _, err := s.openConsole(domain.RunID(id))
		if err == nil {
			return f.Close()
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return err
		}
	}
	return unlinkDiagnostic(filepath.Join(s.interruptionDir(), name))
}
