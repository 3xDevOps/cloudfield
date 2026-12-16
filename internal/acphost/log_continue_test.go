package acphost

import (
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
)

func TestLogContinuesAfterContinuationRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "items.jsonl")
	old, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = old.Append(&Item{Kind: KindNotice, Notice: &Notice{Title: "earlier"}}); err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	if err = ReplaceLogAfter(path, 4812); err != nil {
		t.Fatal(err)
	}
	l, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"one", "two"} {
		if err = l.Append(&Item{Kind: KindNotice, Notice: &Notice{Title: title}}); err != nil {
			t.Fatal(err)
		}
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"reader", "writer"} {
		open := map[string]func(string) (*Log, error){"writer": OpenLog, "reader": OpenLogReadOnly}[name]
		r, openErr := open(path)
		if openErr != nil {
			t.Fatalf("%s: %v", name, openErr)
		}
		page, histErr := r.History(0x7fffffffffffffff, 10)
		if histErr != nil {
			t.Fatalf("%s: %v", name, histErr)
		}
		if len(page.Items) != 2 || page.Items[0].Seq != 4813 || page.Items[1].Seq != 4814 {
			t.Fatalf("%s: items %+v, want seqs 4813 and 4814 only", name, page.Items)
		}
		if page.TruncatedBefore || page.OldestSeq != 4813 {
			t.Fatalf("%s: oldest %d truncated %v, want 4813 and not truncated", name, page.OldestSeq, page.TruncatedBefore)
		}
		if _, found, itemErr := r.Item(4812); itemErr != nil || found {
			t.Fatalf("%s: item 4812 found=%v err=%v, want not in this log", name, found, itemErr)
		}
		if name == "writer" {
			if err = r.Append(&Item{Kind: KindNotice, Notice: &Notice{Title: "three"}}); err != nil {
				t.Fatal(err)
			}
			if r.LastSeq() != 4815 {
				t.Fatalf("last seq = %d, want 4815", r.LastSeq())
			}
		}
		_ = r.Close()
	}
	staged, err := filepath.Glob(path + LogTempPattern)
	if err != nil || len(staged) != 0 {
		t.Fatalf("staged names after the replace = %v, %v, want none", staged, err)
	}
}

func TestCreateLogAfterNeverReplacesALog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m1", "items.jsonl")
	if err := CreateLogAfter(path, 7); err != nil {
		t.Fatal(err)
	}
	l, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Append(&Item{Kind: KindNotice, Notice: &Notice{Title: "one"}}); err != nil {
		t.Fatal(err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	if err = CreateLogAfter(path, 3); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("create over a log = %v, want fs.ErrExist", err)
	}
	r, err := OpenLogReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if r.LastSeq() != 8 {
		t.Fatalf("last seq = %d, want the kept log's 8", r.LastSeq())
	}
	staged, err := filepath.Glob(path + LogTempPattern)
	if err != nil || len(staged) != 0 {
		t.Fatalf("staged names = %v, %v, want none", staged, err)
	}
}

func TestOneOfTwoLogCreatorsWins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "items.jsonl")
	floors := []int64{5, 9}
	errs := make([]error, len(floors))
	var wg sync.WaitGroup
	for i, floor := range floors {
		wg.Go(func() { errs[i] = CreateLogAfter(path, floor) })
	}
	wg.Wait()
	won := -1
	for i, err := range errs {
		switch {
		case err == nil && won < 0:
			won = i
		case !errors.Is(err, fs.ErrExist):
			t.Fatalf("creators returned %v, want one success and one fs.ErrExist", errs)
		}
	}
	if won < 0 {
		t.Fatalf("creators returned %v, want one success", errs)
	}
	l, err := OpenLogReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if l.LastSeq() != floors[won] {
		t.Fatalf("log continues after %d, want the winner's %d", l.LastSeq(), floors[won])
	}
	staged, err := filepath.Glob(path + LogTempPattern)
	if err != nil || len(staged) != 0 {
		t.Fatalf("staged names = %v, %v, want none", staged, err)
	}
}
