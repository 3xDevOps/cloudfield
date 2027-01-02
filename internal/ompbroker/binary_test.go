package ompbroker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// underWay closes once m's last download is over.
func underWay(m *Manager) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.download.done
}

// inPlace is Config.Fetch where the pinned omp is installed already.
func inPlace(context.Context, io.Writer) error { return nil }

func TestTheFirstRequestDownloadsOMPOnceForEveryAccount(t *testing.T) {
	dir := t.TempDir()
	units := &fakeUnits{servers: map[string]*http.Server{}}
	t.Cleanup(func() {
		for name := range units.servers {
			_ = units.Stop(context.Background(), name)
		}
	})
	binary := filepath.Join(dir, "omp")
	var fetches atomic.Int32
	outcome := make(chan error)
	m := NewManager(Config{Binary: binary, Release: "oh-my-pi 1.2.3", Dir: filepath.Join(dir, "accounts"), DataDir: dir, Units: units,
		Bind: symlinkBind, Unbind: os.Remove, UID: os.Getuid(), GID: os.Getgid(), Ready: 5 * time.Second, Grace: 50 * time.Millisecond,
		Fetch: func(_ context.Context, progress io.Writer) error {
			fetches.Add(1)
			_, _ = fmt.Fprintln(progress, "  42 of 276 MB (15%)")
			if err := <-outcome; err != nil {
				return err
			}
			return os.WriteFile(binary, nil, 0o755)
		}})
	f := NewFront(m, filepath.Join(dir, "sessions"), func(_ context.Context, session string) (Account, error) {
		return Account{ID: session, Home: filepath.Join(dir, "homes", session), Prepare: ownUser}, nil
	})
	socks := map[string]string{}
	for _, session := range []string{"ada", "grace"} {
		if err := os.MkdirAll(filepath.Join(dir, "homes", session, ".omp", "agent"), 0o700); err != nil {
			t.Fatal(err)
		}
		var err error
		if socks[session], err = f.Listen(session); err != nil {
			t.Fatal(err)
		}
	}
	m.Refresh()
	if n := fetches.Load(); n != 0 {
		t.Fatalf("a server nobody has used omp on downloaded it %d times", n)
	}

	var wg sync.WaitGroup
	for _, sock := range []string{socks["ada"], socks["ada"], socks["grace"]} {
		wg.Go(func() {
			conn, err := net.Dial("unix", sock)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = fmt.Fprint(conn, "GET /v1/snapshot HTTP/1.1\r\nHost: x\r\n\r\n")
			status, err := bufio.NewReader(conn).ReadString('\n')
			want := "HTTP/1.1 502 cloudfield: the server is downloading oh-my-pi 1.2.3, which holds omp's logins, 42 of 276 MB (15%); start omp again when it finishes\r\n"
			if err != nil || status != want {
				t.Errorf("a request during the download got %q, %v; want %q", status, err, want)
			}
		})
	}
	wg.Wait()
	if n := fetches.Load(); n != 1 {
		t.Fatalf("three first requests downloaded omp %d times", n)
	}

	outcome <- errors.New("checksum mismatch for https://example.com/omp")
	<-underWay(m)
	if code, body := get(t, socks["ada"], "/v1/snapshot"); code != http.StatusBadGateway || fetches.Load() != 2 ||
		!strings.Contains(body, "(the last download failed: checksum mismatch for https://example.com/omp)") {
		t.Fatalf("a request after a failed download got %d %q, %d downloads; want the failure and a second download", code, body, fetches.Load())
	}
	outcome <- nil
	<-underWay(m)
	for _, sock := range socks {
		if code, body := get(t, sock, "/v1/snapshot"); code != http.StatusOK {
			t.Errorf("a request once omp is in place got %d %q", code, body)
		}
	}
	if n := fetches.Load(); n != 2 {
		t.Errorf("omp in place was downloaded again: %d downloads", n)
	}
}

func TestARequestSaysWhyADownloadFailed(t *testing.T) {
	m := NewManager(Config{Binary: filepath.Join(t.TempDir(), "omp"), Release: "oh-my-pi 1.2.3", UID: 1,
		Fetch: func(context.Context, io.Writer) error { return errors.New("GET https://example.com/omp: 503") }})
	if err := m.ready(t.Context()); err == nil || !strings.Contains(err.Error(), "could not download oh-my-pi 1.2.3") || !strings.Contains(err.Error(), "GET https://example.com/omp: 503") {
		t.Fatalf("ready = %v", err)
	}
}

// After an upgrade moved the pin, members who use omp keep the older
// release until the new one is in place, whether or not that succeeds.
func TestAnOlderOMPServesWhileTheNewPinDownloads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		binary := filepath.Join(dir, "omp")
		if err := os.WriteFile(binary, []byte("older"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "accounts", "ada"), 0o700); err != nil {
			t.Fatal(err)
		}
		var fetches atomic.Int32
		m := NewManager(Config{Binary: binary, Dir: filepath.Join(dir, "accounts"), UID: 1,
			Fetch: func(context.Context, io.Writer) error {
				fetches.Add(1)
				time.Sleep(time.Minute)
				return errors.New("no route to host")
			}})
		m.Refresh()
		for range 2 {
			began := time.Now()
			if err := m.ready(t.Context()); err != nil || time.Since(began) != 0 {
				t.Errorf("ready beside an older omp = %v after %s", err, time.Since(began))
			}
			time.Sleep(2 * time.Minute)
		}
		if n := fetches.Load(); n != 1 {
			t.Errorf("the new pin downloaded %d times, want 1", n)
		}
	})
}
