package scheduler

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
	"unicode"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/devexec"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TmpImageCommand is a dev-exec operation of the staged session binary.
const TmpImageCommand = "tmp-image"

const tmpImagePrefix = "tmp:"

// TmpImagePath accepts only canonical handles and returns a path relative to
// the sandbox's /tmp. Both ends validate before using an untrusted handle.
func TmpImagePath(handle string) (string, error) {
	encoded, ok := strings.CutPrefix(handle, tmpImagePrefix)
	if !ok || len(encoded) > base64.RawURLEncoding.EncodedLen(4095) || strings.ContainsAny(encoded, "\r\n") {
		return "", control.ErrInvalid
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	name, ok := strings.CutPrefix(string(data), "/tmp/")
	if err != nil || !ok || name == "." || !fs.ValidPath(name) || strings.Contains(name, `\`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", control.ErrInvalid
	}
	return name, nil
}

// Bound the sandbox's reply independently of the check inside the helper.
type tmpImageBuffer struct{ data []byte }

func (b *tmpImageBuffer) Write(p []byte) (int, error) {
	if len(p) > domain.MaxImageBytes-len(b.data) {
		return 0, errors.New("session image exceeds the size limit")
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (s *Scheduler) openTmpImage(ctx context.Context, id domain.RunID, handle string, auth func() error) (protocol.DevArtifact, io.ReadCloser, error) {
	var artifact protocol.DevArtifact
	name, err := TmpImagePath(handle)
	if err != nil {
		return artifact, nil, err
	}
	// Reading Chat must not start a sleeping or released sandbox.
	release, err := s.holdAwakeNow(id)
	if err != nil {
		return artifact, nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	live, err := s.ResolveLiveRun(ctx, id, false)
	if err != nil {
		return artifact, nil, err
	}
	// Exec caps combined output at 1 MiB. ExecAttached streams losslessly
	// and inherits the session user when User is unset; no sudo is involved.
	rt, ok := s.cfg.Runtime.(runtime.SudoRuntime)
	if !ok {
		return artifact, nil, errors.ErrUnsupported
	}
	var out tmpImageBuffer
	stderr := &tailBuffer{max: 1024}
	code, err := rt.ExecAttached(ctx, live.ContainerID, runtime.AttachedExec{
		Argv:       []string{coordtransport.CLIPath, devexec.Command, TmpImageCommand, handle},
		WorkingDir: "/",
		Stdout:     &out,
		Stderr:     stderr,
	})
	if err != nil {
		return artifact, nil, err
	}
	if code == 125 {
		// Older staged binaries reject unknown dev-exec operations. Never
		// retry with a shell, an image-provided tool or a host path.
		return artifact, nil, errors.New("session image helper unavailable; relaunch with the current server")
	}
	if err = auth(); err != nil {
		return artifact, nil, err
	}
	if code != 0 {
		return artifact, nil, fmt.Errorf("session image reader exited %d: %s", code, strings.TrimSpace(stderr.String()))
	}
	current, err := s.ResolveLiveRun(ctx, id, false)
	if err != nil {
		return artifact, nil, err
	}
	if current.ContainerID != live.ContainerID {
		return artifact, nil, control.ErrStale
	}
	_, mime, err := memberhome.ValidateImage(out.data)
	if err != nil {
		return artifact, nil, err
	}
	artifact = protocol.DevArtifact{ID: handle, RunID: string(id), Path: "/tmp/" + name, ContentType: mime, Bytes: int64(len(out.data))}
	return artifact, io.NopCloser(bytes.NewReader(out.data)), nil
}
