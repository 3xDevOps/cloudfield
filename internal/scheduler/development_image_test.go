package scheduler

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/gif"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func tmpImageHandle(path string) string {
	return tmpImagePrefix + base64.RawURLEncoding.EncodeToString([]byte(path))
}

func TestTmpImagePathRejectsUnsafeSelectors(t *testing.T) {
	for _, path := range []string{"", "/tmp/", "/tmp/.", "/tmpX/a", "tmp/a", "/tmp//a", "/tmp/./a", "/tmp/a/../b", "/tmp/../etc/passwd", "/tmp/..\\b", "/tmp/a\n", "/tmp/\x00", "/tmp/\xff", "/tmp/" + strings.Repeat("x", 4091)} {
		if _, err := TmpImagePath(tmpImageHandle(path)); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
	valid := tmpImageHandle("/tmp/ab")
	for _, handle := range []string{valid + "==", valid + "\n", valid[:len(valid)-1] + "h", "tmp:!"} {
		if _, err := TmpImagePath(handle); err == nil {
			t.Fatalf("accepted noncanonical %q", handle)
		}
	}
}

type tmpImageRuntime struct {
	*fakeRuntime
	data    []byte
	failure string
	done    func()
}

func (r *tmpImageRuntime) SettingUp(runtime.ID) bool { return false }

func (r *tmpImageRuntime) ExecAttached(_ context.Context, _ runtime.ID, spec runtime.AttachedExec) (int, error) {
	if spec.User != "" {
		return 1, errors.New("image read overrides the session user")
	}
	if r.failure != "" {
		_, err := io.WriteString(spec.Stderr, r.failure)
		return 1, err
	}
	_, err := spec.Stdout.Write(r.data)
	if r.done != nil {
		r.done()
	}
	return 0, err
}

func TestTmpImageDoesNotWakeChat(t *testing.T) {
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "end of turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	_, _, err := e.sched.openTmpImage(t.Context(), run.ID, tmpImageHandle("/tmp/plot.png"), func() error { return nil })
	if !errors.Is(err, errAsleep) || e.sched.Sleep(run.ID).AsleepSince == nil {
		t.Fatalf("read must leave the session asleep and explain how to wake it: %v", err)
	}
}

func TestTmpImageLiveArtifactValidatesAndReauthorizes(t *testing.T) {
	var rt *tmpImageRuntime
	e := newTestEnv(t, func(c *Config) {
		c.Control = control.New(control.Config{})
		rt = &tmpImageRuntime{fakeRuntime: c.Runtime.(*fakeRuntime)}
		c.Runtime = rt
	})
	run, _ := e.launchFake(t, "live image")
	p := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	handle := tmpImageHandle("/tmp/draft proof/01-desktop.png")
	var denied error
	auth := func() error { return denied }
	var img bytes.Buffer
	if err := gif.Encode(&img, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	rt.data = img.Bytes()
	artifact, r, err := e.sched.OpenDevelopmentArtifact(t.Context(), run.ID, p, handle, auth)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if artifact.ContentType != "image/gif" || artifact.Bytes != int64(img.Len()) || artifact.ID != handle || artifact.RunID != string(run.ID) {
		t.Fatalf("incorrect image identity or metadata: %+v", artifact)
	}
	var header [6]byte
	if _, err := io.ReadFull(r, header[:]); err != nil || !bytes.Equal(header[:], img.Bytes()[:6]) {
		t.Fatalf("image header %q: %v", header, err)
	}
	denied = permissions.ErrDenied
	if n, err := r.Read(header[:]); n != 0 || !errors.Is(err, denied) {
		t.Fatalf("revoked image read: %d, %v", n, err)
	}
	denied = nil
	rt.done = func() { denied = permissions.ErrDenied }
	if _, _, err := e.sched.OpenDevelopmentArtifact(t.Context(), run.ID, p, handle, auth); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("revoked during sandbox read: %v", err)
	}
	denied, rt.done = nil, nil
	rt.failure = "unsupported or invalid image format"
	if _, _, err := e.sched.OpenDevelopmentArtifact(t.Context(), run.ID, p, handle, auth); err == nil || !strings.Contains(err.Error(), rt.failure) {
		t.Fatalf("lost image error: %v", err)
	}
	rt.failure = ""
	large := make([]byte, domain.MaxImageBytes+1)
	copy(large, img.Bytes())
	for _, data := range [][]byte{[]byte("<svg/>"), large} {
		rt.data = data
		if _, _, err := e.sched.OpenDevelopmentArtifact(t.Context(), run.ID, p, handle, auth); err == nil {
			t.Fatalf("published invalid sandbox response (%d bytes)", len(data))
		}
	}
}

type afterRowRead struct{}

// rowReadStore runs the call's afterRowRead function once GetRun has the row.
type rowReadStore struct{ store.Store }

func (s rowReadStore) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	run, err := s.Store.GetRun(ctx, id)
	if then, ok := ctx.Value(afterRowRead{}).(func()); ok {
		then()
	}
	return run, err
}

func TestTmpImageReadsAsTheSessionsStatusChanges(t *testing.T) {
	for _, tc := range []struct {
		to   domain.RunStatus
		read bool
	}{{domain.RunNeedsAttention, true}, {domain.RunCompleted, false}} {
		t.Run(string(tc.to), func(t *testing.T) {
			var rt *tmpImageRuntime
			e := newTestEnv(t, func(c *Config) {
				c.Control = control.New(control.Config{})
				c.Store = rowReadStore{c.Store}
				rt = &tmpImageRuntime{fakeRuntime: c.Runtime.(*fakeRuntime)}
				c.Runtime = rt
			})
			run, _ := e.launchFake(t, "picture at the end of a turn")
			var img bytes.Buffer
			if err := gif.Encode(&img, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
				t.Fatal(err)
			}
			rt.data = img.Bytes()
			ctx := context.WithValue(t.Context(), afterRowRead{}, sync.OnceFunc(func() {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				if err := e.sched.transitionLocked(t.Context(), run.ID, run.WorkspaceID, domain.RunRunning, tc.to, "", ""); err != nil {
					t.Error(err)
				}
			}))
			artifact, _, err := e.sched.openTmpImage(ctx, run.ID, tmpImageHandle("/tmp/shot.png"), func() error { return nil })
			if (err == nil) != tc.read || tc.read && artifact.Bytes != int64(img.Len()) {
				t.Fatalf("read as the session became %s = %+v, %v", tc.to, artifact, err)
			}
		})
	}
}
