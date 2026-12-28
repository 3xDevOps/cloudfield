package vm

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// namedValues is where a team's VM keeps the values of the variables its
// spec names in SecretEnv: on its data disk, in whole blocks past the end
// of the disk's filesystem, written once when the VM is made. The record
// keeps the names alone and says which bytes of the disk hold the values.
// The guest writes that disk, so nothing on it is believed: the bytes are
// used only when they hash to Digest, which no unit can write.
type namedValues struct {
	Offset int64 `json:"offset"`
	Length int64 `json:"length"`
	// Digest is the SHA-256 of the VM's key and the bytes. They start with
	// a salt kept nowhere else, so the digest does not let a value be
	// guessed.
	Digest string `json:"digest"`
}

// valuesOnDisk is the bytes namedValues points at, as JSON.
type valuesOnDisk struct {
	Salt   string            `json:"salt"`
	Values map[string]string `json:"values"`
}

const (
	valuesBlock = 4096
	// maxValuesBytes is more than a process can be started with.
	maxValuesBytes = 8 << 20
)

func valuesDigest(key string, body []byte) string {
	h := sha256.New()
	_, _ = io.WriteString(h, "named values of VM "+key+"\n")
	_, _ = h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// keepValues moves the values of rec's SecretEnv from rec.Env to its data
// disk when the VM is a team's. Any other VM's record is left as it is.
func (e *engine) keepValues(rec *record) error {
	if e.place(rec.Key).team == "" {
		return nil
	}
	values := map[string]string{}
	env := slices.Clone(rec.Env)
	for i, pair := range env {
		if name, value, ok := strings.Cut(pair, "="); ok && slices.Contains(rec.SecretEnv, name) {
			values[name], env[i] = value, name
		}
	}
	if len(values) == 0 {
		return nil
	}
	if rec.Data.Path == "" {
		return fmt.Errorf("vm runtime: VM %s has no data disk to keep the values of %s on", rec.Key, strings.Join(rec.SecretEnv, ", "))
	}
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("vm runtime: VM %s: %w", rec.Key, err)
	}
	body, err := json.Marshal(valuesOnDisk{Salt: hex.EncodeToString(salt), Values: values})
	if err != nil {
		return fmt.Errorf("vm runtime: VM %s: encode its named values: %w", rec.Key, err)
	}
	if len(body) > maxValuesBytes {
		return fmt.Errorf("vm runtime: VM %s: the values of %s take %d bytes, and a VM keeps %d", rec.Key, strings.Join(rec.SecretEnv, ", "), len(body), maxValuesBytes)
	}
	offset, err := appendBlocks(rec.Data.Path, body)
	if err != nil {
		return fmt.Errorf("vm runtime: VM %s: keep its named values on its data disk: %w", rec.Key, err)
	}
	rec.Env, rec.Named = env, &namedValues{Offset: offset, Length: int64(len(body)), Digest: valuesDigest(rec.Key, body)}
	return nil
}

// env is rec.Env with the value of each variable the record keeps by name
// alone. It fails unless the data disk still holds the bytes written when
// the VM was made: the VM never runs with a value missing or changed.
func (e *engine) env(rec *record) ([]string, error) {
	named := func(pair string) bool {
		return !strings.Contains(pair, "=") && slices.Contains(rec.SecretEnv, pair)
	}
	if !slices.ContainsFunc(rec.Env, named) {
		return rec.Env, nil
	}
	changed := fmt.Errorf("vm runtime: VM %s: its data disk no longer holds the values of %s as they were written when it was made: %w", rec.Key, strings.Join(rec.SecretEnv, ", "), runtime.ErrValuesChanged)
	if rec.Named == nil || rec.Named.Offset < 0 || rec.Named.Length < 0 || rec.Named.Length > maxValuesBytes {
		return nil, changed
	}
	body, err := readAt(rec.Data.Path, rec.Named.Offset, rec.Named.Length)
	if errors.Is(err, errShortDisk) || errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w (%w)", changed, err)
	}
	if err != nil {
		// A read that failed says nothing of what the disk holds.
		return nil, fmt.Errorf("vm runtime: VM %s: read the values of %s from its data disk: %w", rec.Key, strings.Join(rec.SecretEnv, ", "), err)
	}
	if !hmac.Equal([]byte(valuesDigest(rec.Key, body)), []byte(rec.Named.Digest)) {
		return nil, changed
	}
	var kept valuesOnDisk
	if json.Unmarshal(body, &kept) != nil {
		return nil, changed
	}
	env := slices.Clone(rec.Env)
	for i, pair := range env {
		if !named(pair) {
			continue
		}
		value, ok := kept.Values[pair]
		if !ok {
			return nil, changed
		}
		env[i] = pair + "=" + value
	}
	return env, nil
}

// appendBlocks writes body after the last whole block of the disk at path,
// grows the file to whole blocks again and syncs it. It returns where body
// starts.
func appendBlocks(path string, body []byte) (int64, error) {
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return 0, errors.Join(err, f.Close())
	}
	offset := wholeBlocks(info.Size())
	_, err = f.WriteAt(body, offset)
	err = errors.Join(err, f.Truncate(offset+wholeBlocks(int64(len(body)))), f.Sync(), f.Close())
	return offset, err
}

var errShortDisk = errors.New("no regular file of that many bytes")

// readAt reads length bytes at offset of the regular file at path, never
// through a link.
func readAt(path string, offset, length int64) ([]byte, error) {
	// The VM's unit could have put a pipe there, which would never open.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < offset+length {
		return nil, errShortDisk
	}
	body := make([]byte, length)
	_, err = f.ReadAt(body, offset)
	return body, err
}

func wholeBlocks(n int64) int64 { return (n + valuesBlock - 1) / valuesBlock * valuesBlock }
