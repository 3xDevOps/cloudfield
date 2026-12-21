package workerrelease

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestConfirmedSyncsAfterItFindsBothRecords(t *testing.T) {
	d := open(t, t.TempDir())
	op, inv := captured()
	c, err := d.Deliver(context.Background(), op, inv, (&link{answer: lost}).send)
	wantUnconfirmed(t, "the answer is lost", c, err)
	_, _, result, err := records(op)
	if err != nil {
		t.Fatal(err)
	}
	confirmation := d.path(op.ID, ".confirmation")
	publish := func() {
		if writeErr := os.WriteFile(confirmation, result, 0o600); writeErr != nil {
			t.Error(writeErr)
		}
	}

	// The confirmation gets its name just after a sync returns, as it
	// does when another call's answer arrives then.
	synced := false
	d.flush = func(dir string) error {
		if _, statErr := os.Stat(confirmation); statErr == nil {
			synced = true
		}
		flushErr := syncDir(dir)
		publish()
		return flushErr
	}
	if _, err = d.Confirmed(op); err == nil && !synced {
		t.Fatal("confirmed a record whose name no sync followed")
	}

	publish()
	c, err = d.Confirmed(op)
	wantConfirmed(t, "both records are stored", op, c, err)
	if !synced {
		t.Fatal("confirmed without a sync")
	}

	failed := errors.New("the disk is gone")
	d.flush = func(string) error { return failed }
	c, err = d.Confirmed(op)
	wantUnconfirmed(t, "the sync fails", c, err)
	if !errors.Is(err, failed) {
		t.Fatalf("the sync's error is hidden: %v", err)
	}
}

// physical is a new directory under the name no link is part of.
func physical(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// above lists dir and every directory over it, the nearest first.
func above(t *testing.T, dir string) []string {
	t.Helper()
	at, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	all := []string{at}
	for parent := filepath.Dir(at); parent != at; at, parent = parent, filepath.Dir(parent) {
		all = append(all, parent)
	}
	return all
}

func TestOpenDeliveriesSyncsEveryDirectoryOfThePath(t *testing.T) {
	relative := filepath.Join("controller", "releases")
	slash := string(filepath.Separator)
	for name, spell := range map[string]func(root string) string{
		"absolute":                 func(root string) string { return filepath.Join(root, relative) },
		"absolute, trailing slash": func(root string) string { return filepath.Join(root, relative) + slash },
		"relative":                 func(string) string { return relative },
		"relative, trailing slash": func(string) string { return relative + slash },
	} {
		t.Run(name, func(t *testing.T) {
			root := physical(t)
			t.Chdir(root)
			dir := spell(root)
			var synced []string
			d, err := openDeliveries(dir, LocalDisk, func(p string) error {
				synced = append(synced, p)
				return syncDir(p)
			})
			if err != nil {
				t.Fatal(err)
			}
			// The third is root, which was there and now names a new directory.
			if want := above(t, dir); !reflect.DeepEqual(synced, want) {
				t.Fatalf("synced %v, want %v", synced, want)
			}

			op, inv := captured()
			c, err := d.Deliver(context.Background(), op, inv, (&link{}).send)
			wantConfirmed(t, "deliver", op, c, err)
			if got := files(t, filepath.Join(root, relative)); len(got) != 2 {
				t.Fatalf("the directory holds %v", got)
			}
		})
	}
}

func TestOpenDeliveriesSyncsTheWholePathAgainAfterAFailure(t *testing.T) {
	root := physical(t)
	dir := filepath.Join(root, "controller", "releases")
	failed := errors.New("the disk is gone")
	d, err := openDeliveries(dir, LocalDisk, func(p string) error {
		if p == root {
			return failed
		}
		return syncDir(p)
	})
	if !errors.Is(err, failed) || d != nil {
		t.Fatalf("opened though the directory that names the path's first new directory was not synced: %v", err)
	}

	var synced []string
	if _, err = openDeliveries(dir, LocalDisk, func(p string) error {
		synced = append(synced, p)
		return syncDir(p)
	}); err != nil {
		t.Fatal(err)
	}
	if want := above(t, dir); !reflect.DeepEqual(synced, want) {
		t.Fatalf("after a failed call synced %v, want %v", synced, want)
	}
}

func TestOpenDeliveriesSyncsTheDirectoryALinkedPathLeadsTo(t *testing.T) {
	slash := string(filepath.Separator)
	for name, spell := range map[string]func(logical string) string{
		"relative": func(string) string { return ".." + slash + "state" },
		"absolute": func(logical string) string { return logical + slash + ".." + slash + "state" },
	} {
		t.Run(name, func(t *testing.T) {
			base := physical(t)
			// The working directory is app/current, a link to
			// srv/versions/v2: ../state is srv/versions/state, not the
			// app/state its spelling cleans to.
			logical := filepath.Join(base, "app", "current")
			beside := filepath.Join(base, "app", "state")
			version := filepath.Join(base, "srv", "versions", "v2")
			parent := filepath.Dir(version)
			actual := filepath.Join(parent, "state")
			for _, made := range []string{beside, version} {
				if err := os.MkdirAll(made, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(version, logical); err != nil {
				t.Fatal(err)
			}
			t.Chdir(logical)
			t.Setenv("PWD", logical)
			dir := spell(logical)

			failed := errors.New("the disk is gone")
			d, err := openDeliveries(dir, LocalDisk, func(p string) error {
				if p == parent {
					return failed
				}
				return syncDir(p)
			})
			if !errors.Is(err, failed) || d != nil {
				t.Fatalf("opened though the directory that names the new one was not synced: %v", err)
			}

			var synced []string
			d, err = openDeliveries(dir, LocalDisk, func(p string) error {
				synced = append(synced, p)
				return syncDir(p)
			})
			if err != nil {
				t.Fatal(err)
			}
			if want := above(t, actual); !reflect.DeepEqual(synced, want) {
				t.Fatalf("synced %v, want %v", synced, want)
			}

			t.Chdir(base)
			op, inv := captured()
			c, err := d.Deliver(context.Background(), op, inv, (&link{}).send)
			wantConfirmed(t, "deliver from another working directory", op, c, err)
			if kept, other := files(t, actual), files(t, beside); len(kept) != 2 || len(other) != 0 {
				t.Fatalf("the directory holds %v, the one beside the link %v", kept, other)
			}
			c, err = open(t, actual).Confirmed(op)
			wantConfirmed(t, "reopened", op, c, err)
		})
	}
}
