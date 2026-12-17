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
	"testing"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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
