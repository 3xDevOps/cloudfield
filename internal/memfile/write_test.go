//go:build !windows

package memfile

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestMemoryFilesReplacedAtomically(t *testing.T) {
	dir := t.TempDir()
	texts := []string{strings.Repeat("a", 20000), strings.Repeat("b", 3000)}
	if err := WriteFiles(dir, "instructions", texts[0]); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var (
		mu  sync.Mutex
		bad []string
	)
	fail := func(s string) { mu.Lock(); bad = append(bad, s); mu.Unlock() }
	for _, name := range []string{"MEMORY.md", "AGENTS.md", "CLAUDE.md"} {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					fail(err.Error())
					return
				}
				body := strings.TrimPrefix(string(b), "instructions\n\n")
				if body != texts[0] && body != texts[1] {
					fail(name + ": partial file")
					return
				}
			}
		})
	}
	for i := range 200 {
		if err := WriteFiles(dir, "instructions", texts[i%2]); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	if len(bad) > 0 {
		t.Fatal(bad)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*.tmp-*"))
	if len(left) > 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}
