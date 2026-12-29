//go:build windows

package localops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestShellLinkLaunchesNativeConsumer(t *testing.T) {
	root := t.TempDir()
	workingDir := filepath.Join(root, "shortcut target & José")
	linkDir := filepath.Join(root, "Start Menu & Ł")
	launcherDir := filepath.Join(root, "launcher cwd")
	for _, dir := range []string{workingDir, linkDir, launcherDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	const markerName = "shell-link-marker.txt"
	const markerContents = "native shell link fixture"
	fixtureSource := filepath.Join(root, "shell-link-fixture.go")
	fixture := filepath.Join(workingDir, "fixture & 日本.exe")
	source := `package main

import "os"

func main() {
	if err := os.WriteFile("shell-link-marker.txt", []byte("native shell link fixture"), 0o644); err != nil {
		panic(err)
	}
}
`
	if err := os.WriteFile(fixtureSource, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}

	goExe, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("locate Go for shortcut fixture: %v", err)
	}
	buildStart := time.Now()
	buildCtx, cancelBuild := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancelBuild()
	build := exec.CommandContext(buildCtx, goExe, "build", "-o", fixture, fixtureSource)
	build.Dir = root
	build.Env = append(os.Environ(), "GO111MODULE=off", "GOWORK=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build shortcut fixture after %s: %v\n%s", time.Since(buildStart), err, output)
	}
	t.Logf("built shortcut fixture in %s", time.Since(buildStart))

	shortcut := filepath.Join(linkDir, "Cloudfield & 日本.lnk")
	writeStart := time.Now()
	if err := writeShellLink(shortcut, fixture, workingDir); err != nil {
		t.Fatalf("writeShellLink after %s: %v", time.Since(writeStart), err)
	}
	t.Logf("wrote shortcut in %s", time.Since(writeStart))

	t.Chdir(launcherDir)
	var steps shellLaunchSteps
	launchStart := time.Now()
	deadline := launchStart.Add(30 * time.Second)
	done := make(chan error, 1)
	go func() { done <- shellExecuteAndWait(shortcut, deadline, &steps) }()
	var launchErr error
	select {
	case launchErr = <-done:
	case <-time.After(time.Until(deadline) + 5*time.Second):
		launchErr = errors.New("ShellExecuteExW did not return within 5 s after the deadline")
	}
	if launchErr != nil {
		elapsed := time.Since(launchStart)
		var processes string
		listCtx, cancelList := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancelList()
		for _, image := range []string{"fixture*", "OpenWith.exe"} {
			list, listErr := exec.CommandContext(listCtx, "tasklist.exe", "/fo", "csv", "/fi", "IMAGENAME eq "+image).CombinedOutput()
			processes += fmt.Sprintf("\ntasklist for %s after the failure (err %v):\n%s", image, listErr, list)
		}
		var marker string
		if info, statErr := os.Stat(filepath.Join(workingDir, markerName)); statErr != nil {
			marker = statErr.Error()
		} else {
			marker = "written " + info.ModTime().Format(time.RFC3339Nano)
		}
		t.Fatalf("launch shortcut through ShellExecute at %s failed after %s: %v; fixture marker: %s\n%s%s", launchStart.Format(time.RFC3339Nano), elapsed, launchErr, marker, steps.String(), processes)
	}
	t.Logf("launched shortcut in %s:\n%s", time.Since(launchStart), steps.String())

	contents, err := os.ReadFile(filepath.Join(workingDir, markerName))
	if err != nil {
		t.Fatalf("read marker in shortcut working directory: %v", err)
	}
	if string(contents) != markerContents {
		t.Fatalf("fixture marker = %q, want %q", contents, markerContents)
	}
}

type shellLaunchSteps struct {
	mu    sync.Mutex
	lines strings.Builder
}

func (s *shellLaunchSteps) step(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(&s.lines, "%s %s\n", text, time.Now().Format(time.RFC3339Nano))
}

func (s *shellLaunchSteps) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lines.String()
}

// shellExecuteInfo is SHELLEXECUTEINFOW from shellapi.h.
type shellExecuteInfo struct {
	size          uint32
	mask          uint32
	hwnd          windows.Handle
	verb          *uint16
	file          *uint16
	parameters    *uint16
	directory     *uint16
	show          int32
	instApp       windows.Handle
	idList        uintptr
	class         *uint16
	keyClass      windows.Handle
	hotKey        uint32
	iconOrMonitor windows.Handle
	process       windows.Handle
}

const (
	seeMaskNoCloseProcess = 0x40
	seeMaskNoAsync        = 0x100
	seeMaskFlagNoUI       = 0x400
)

var shellExecuteExW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

func shellExecuteAndWait(file string, deadline time.Time, steps *shellLaunchSteps) error {
	path, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return fmt.Errorf("encode shortcut path: %w", err)
	}
	if err := shellExecuteExW.Find(); err != nil {
		return fmt.Errorf("resolve shell32.dll!ShellExecuteExW: %w", err)
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// ShellExecuteExW may hand the file to a shell extension, which needs an
	// initialized single-threaded apartment on the calling thread.
	result, _, _ := shellLinkCoInitializeEx.Call(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if err := shellLinkHRESULT("CoInitializeEx", result); err != nil {
		return err
	}
	defer shellLinkCoUninitialize.Call()
	steps.step("COM initialized")

	info := shellExecuteInfo{
		mask: seeMaskNoCloseProcess | seeMaskNoAsync | seeMaskFlagNoUI,
		file: path,
		show: windows.SW_SHOWNORMAL,
	}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, callErr := shellExecuteExW.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		return fmt.Errorf("ShellExecuteExW: %w (hInstApp %d)", callErr, info.instApp)
	}
	if info.process == 0 {
		return errors.New("ShellExecuteExW returned no process")
	}
	defer windows.CloseHandle(info.process)
	pid, err := windows.GetProcessId(info.process)
	if err != nil {
		return fmt.Errorf("GetProcessId: %w", err)
	}
	steps.step(fmt.Sprintf("ShellExecuteExW returned pid %d", pid))

	event, err := windows.WaitForSingleObject(info.process, uint32(max(time.Until(deadline), 0).Milliseconds()))
	if err != nil {
		return fmt.Errorf("wait for pid %d: %w", pid, err)
	}
	if event != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("pid %d still running at the deadline (wait result 0x%x)", pid, event)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil {
		return fmt.Errorf("exit code of pid %d: %w", pid, err)
	}
	steps.step(fmt.Sprintf("pid %d exited with %d", pid, code))
	if code != 0 {
		return fmt.Errorf("pid %d exited with %d", pid, code)
	}
	return nil
}
