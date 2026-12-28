package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/signinfile"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func (s *Scheduler) SupportsCodexAPIKey() bool {
	_, override := s.harnesses["codex"]
	_, managed := s.cfg.Runtime.(runtime.ManagedExecRuntime)
	return !override && managed && s.cfg.Homes != nil
}

func (s *Scheduler) StageCodexAPIKey(ctx context.Context, member domain.MemberID, key string) ([]byte, error) {
	if s.cfg.ScopedSessions {
		// The key would be staged in the terminal, which holds no login.
		return nil, &loginError{store.ErrConflict, "this server runs scoped sessions, which save no OpenAI API key as the default Codex login: the key would pass through your terminal, which holds no agent login on this server. Sign Codex in with cloudfield agent login codex"}
	}
	lock := s.terminalLock(member)
	lock.Lock()
	defer lock.Unlock()
	if _, err := s.ensureTerminalAdmittedLocked(ctx, member); err != nil {
		return nil, err
	}
	sup := s.lookupLiveTerminal(member)
	if sup == nil {
		return nil, ErrTerminalNotRunning
	}
	managed, ok := s.cfg.Runtime.(runtime.ManagedExecRuntime)
	if !ok {
		return nil, errors.New("this runtime cannot run codex login without a terminal")
	}
	data, err := s.cfg.Homes.StageCodexLogin(member, func(rel string) error {
		command, err := managed.StartExecPipe(ctx, sup.containerID, runtime.ExecSpec{
			Argv:        []string{"codex", "login", "--with-api-key"},
			Env:         []string{"CODEX_HOME=" + path.Join(sup.home, rel)},
			WorkingDir:  sup.home,
			CreationKey: "codex-login-" + rand.Text(),
		})
		if err != nil {
			return errors.New("could not start codex login --with-api-key in your environment")
		}
		return runCodexLogin(ctx, command, key)
	})
	if err != nil {
		return nil, err
	}
	if err = verifyCodexKey(data, key); err != nil {
		return nil, err
	}
	return data, nil
}

func verifyCodexKey(data []byte, key string) error {
	mode, err := signinfile.CodexMode(data)
	var fields map[string]json.RawMessage
	var saved string
	if err != nil || mode != signinfile.CodexAPIKey || json.Unmarshal(data, &fields) != nil ||
		json.Unmarshal(fields["OPENAI_API_KEY"], &saved) != nil || saved != key {
		return errors.New("codex login --with-api-key exited 0 without saving the supplied key in auth.json")
	}
	return nil
}

func runCodexLogin(ctx context.Context, command runtime.ManagedExec, key string) error {
	finished := false
	defer func() {
		if !finished {
			stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = command.Stop(stop, time.Second)
		}
		_ = command.Detach()
	}()
	att := command.Attachment()
	var in io.WriteCloser
	if att != nil {
		in = att.Stdin()
	}
	if in == nil {
		return errors.New("codex login has no input pipe")
	}
	// Neither stream is safe to forward, even on a failed login.
	for _, r := range []io.Reader{att.Stdout(), att.Stderr()} {
		if r != nil {
			go func() { _, _ = io.Copy(io.Discard, r) }()
		}
	}
	written := make(chan error, 1)
	go func() {
		n, err := io.WriteString(in, key)
		if err == nil && n != len(key) {
			err = io.ErrShortWrite
		}
		written <- errors.Join(err, in.Close()) // Codex reads until EOF.
	}()
	exit, err := command.Wait(ctx)
	if err != nil {
		return errors.New("codex login --with-api-key did not finish")
	}
	finished = true
	if exit.Code != 0 {
		return fmt.Errorf("codex login --with-api-key exited %d", exit.Code)
	}
	select {
	case err := <-written:
		if err != nil {
			return errors.New("could not send the key to codex login")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
