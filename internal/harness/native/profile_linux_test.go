package native

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
)

func TestProfiles(t *testing.T) {
	const log = `{"seq":1,"kind":"message","message":{"role":"user","text":"hello"}}` + "\n"
	ctx := t.Context()
	p := Profiles{Dir: t.TempDir()}
	src := Profile{Home: home(t)}
	if err := src.Home.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := src.Home.WriteFile(dir+"/"+name, []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	scope := Scope{Run: "run", Team: "team", Worker: "worker", ControllerRevision: 1, Attempt: 1, Generation: 1, Wake: 2, Image: artifact.Digest{1}, Adapter: "pi", Schema: 3, Mode: "acp", NativeID: id, CWD: "/workspace", ACPHistory: sha256.Sum256([]byte(log))}
	previous := artifact.Digest{2}
	for _, reader := range []io.Reader{nil, strings.NewReader(log + "\n"), io.MultiReader(strings.NewReader(log), iotest.ErrReader(io.ErrUnexpectedEOF))} {
		if _, err := p.Save(ctx, src, scope, previous, reader); err == nil {
			t.Fatal("accepted incomplete history")
		}
	}
	if entries, err := os.ReadDir(p.Dir); err != nil || len(entries) != 0 {
		t.Fatal("published an incomplete copy", err)
	}
	ref, err := p.Save(ctx, src, scope, previous, strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	if again, saveErr := p.Save(ctx, src, scope, previous, strings.NewReader(log)); saveErr != nil || again != ref {
		t.Fatal("retry", saveErr)
	}
	next, err := p.Save(ctx, src, scope, ref.Pin, strings.NewReader(log))
	if err != nil || next.Pin == ref.Pin {
		t.Fatal("previous selection", err)
	}
	kept := Profiles{Dir: t.TempDir()}
	if err = os.CopyFS(kept.Dir, os.DirFS(p.Dir)); err != nil {
		t.Fatal(err)
	}
	prior := filepath.Join(p.Dir, hex.EncodeToString(ref.Pin[:]), "items.jsonl")
	if err = os.Truncate(prior, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Save(ctx, src, scope, previous, strings.NewReader(log)); err == nil || p.Verify(ctx, ref) == nil {
		t.Fatal("retry replaced the previous copy")
	}
	if err = os.RemoveAll(src.Home.Name()); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(p.Dir); err != nil {
		t.Fatal(err)
	}
	copyRoot, err := os.OpenRoot(kept.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = copyRoot.Close() }()
	if err = VerifyCopy(ctx, ref, copyRoot.Open); err != nil {
		t.Fatal(err)
	}
	dst := Profile{Home: home(t)}
	if err = kept.Restore(ctx, dst, ref); err != nil {
		t.Fatal(err)
	}
	if err = kept.Check(ctx, dst, ref, strings.NewReader(log)); err != nil {
		t.Fatal(err)
	}
	if kept.Check(ctx, dst, ref, nil) == nil || kept.Check(ctx, dst, ref, strings.NewReader(strings.ReplaceAll(log, "hello", "other"))) == nil {
		t.Fatal("expected the original log")
	}
	if err = dst.Home.WriteFile(dir+"/"+name, []byte(strings.ReplaceAll(history, "hello", "other")), 0600); err != nil {
		t.Fatal(err)
	}
	if kept.Check(ctx, dst, ref, strings.NewReader(log)) == nil {
		t.Fatal("expected the original conversation")
	}
	for _, change := range []func(*Ref){
		func(r *Ref) { r.Previous[0]++ }, func(r *Ref) { r.Scope.Wake++ }, func(r *Ref) { r.Scope.NativeID = otherClaude }, func(r *Ref) { r.Pin = next.Pin },
	} {
		bad := ref
		change(&bad)
		if kept.Verify(ctx, bad) == nil {
			t.Fatal("mismatched selection")
		}
	}
	folder := filepath.Join(kept.Dir, hex.EncodeToString(ref.Pin[:]))
	extra := filepath.Join(folder, "extra")
	if err = os.WriteFile(extra, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if kept.Verify(ctx, ref) == nil || VerifyCopy(ctx, ref, copyRoot.Open) == nil {
		t.Fatal("unexpected file")
	}
	if err = os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 3 {
		t.Fatal("saved files", err)
	}
	empty := Profile{Home: home(t)}
	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name())
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err = os.WriteFile(path, data[:len(data)-1], 0600); err != nil {
			t.Fatal(err)
		}
		if kept.Restore(ctx, empty, ref) == nil || VerifyCopy(ctx, ref, copyRoot.Open) == nil {
			t.Fatal("restored an incomplete copy")
		}
		if _, err = empty.Home.Stat(".pi"); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("restored before verification", err)
		}
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = kept.Verify(ctx, next); err != nil {
		t.Fatal(err)
	}
}

func TestProfilesCodexVM(t *testing.T) {
	const rel = ".codex/sessions/2026/01/02/rollout-2026-01-02T03-04-05-" + id + ".jsonl"
	const data = `{"timestamp":"2026-01-02T03:04:05.000Z","type":"session_meta","payload":{"id":"` + id + `","timestamp":"2026-01-02T03:04:05.000Z","cwd":"/workspace","originator":"test","cli_version":"0.173.0","source":"cli","model_provider":"openai"}}
{"timestamp":"2026-01-02T03:04:06.000Z","type":"event_msg","payload":{"type":"user_message","message":"hello","images":[]}}
`
	ctx := t.Context()
	scope := Scope{Run: "run", Team: "team", Worker: "worker", ControllerRevision: 1, Attempt: 1, Generation: 1, Wake: 2, Image: artifact.Digest{1}, Adapter: "codex", Schema: 5, Mode: "tui", NativeID: id, CWD: "/workspace", CodexHome: "/home/member", CodexVM: true}
	vm, db := codexFixture(t, ".")
	src := Profile{Home: home(t), VM: vm}
	if err := src.Home.MkdirAll(filepath.Dir(rel), 0700); err != nil {
		t.Fatal(err)
	}
	if err := src.Home.WriteFile(rel, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO threads(id,rollout_path,cwd,archived,created_at,updated_at,source,model_provider,title,sandbox_policy,approval_mode)
 VALUES(?,?,?,0,1767323045,1767323046,'cli','local','hello','{}','on-request')`, id, filepath.Join(scope.CodexHome, rel), scope.CWD); err != nil {
		t.Fatal(err)
	}
	p := Profiles{Dir: t.TempDir()}
	ref, err := p.Save(ctx, src, scope, artifact.Digest{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Save(ctx, Profile{Home: src.Home}, scope, artifact.Digest{}, nil); err == nil {
		t.Fatal("expected VM state")
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(src.Home.Name()); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(vm.Name()); err != nil {
		t.Fatal(err)
	}
	fresh, initDB := codexFixture(t, ".")
	if err = initDB.Close(); err != nil {
		t.Fatal(err)
	}
	dst := Profile{Home: home(t), VM: fresh}
	if err = p.Restore(ctx, dst, ref); err != nil {
		t.Fatal(err)
	}
	if err = p.Check(ctx, dst, ref, nil); err != nil {
		t.Fatal(err)
	}
	if err = dst.Home.Remove(rel); err != nil {
		t.Fatal(err)
	}
	if err = p.Resume(ctx, dst, ref, nil, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if err = fresh.Remove("state_5.sqlite"); err != nil {
		t.Fatal(err)
	}
	if p.Check(ctx, dst, ref, nil) == nil {
		t.Fatal("expected the restored database")
	}
}
