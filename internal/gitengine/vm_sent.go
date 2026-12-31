package gitengine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// sentObjectBytes is what each object a VM sends counts beside its content,
// and a limit over it the most objects one transfer within that limit may
// hold. The tree check charges each entry its `ls-tree -l` line against
// about the same bound, at least 63 bytes for a SHA-1 id and a one-byte name.
var sentObjectBytes uint64 = 64

// sentPack is the index of the one pack a receive from a VM wrote: the ids
// of its objects, sorted, hashSize bytes each.
type sentPack struct {
	ids      []byte
	hashSize int
}

func (p *sentPack) len() int {
	if p.hashSize == 0 {
		return 0
	}
	return len(p.ids) / p.hashSize
}

func (p *sentPack) id(i int) string {
	return hex.EncodeToString(p.ids[i*p.hashSize : (i+1)*p.hashSize])
}

// find is the position of id in p, -1 when p does not hold it.
func (p *sentPack) find(id string) int {
	raw, err := hex.DecodeString(id)
	if err != nil || len(raw) != p.hashSize {
		return -1
	}
	n := p.len()
	i := sort.Search(n, func(i int) bool { return bytes.Compare(p.ids[i*p.hashSize:(i+1)*p.hashSize], raw) >= 0 })
	if i < n && bytes.Equal(p.ids[i*p.hashSize:(i+1)*p.hashSize], raw) {
		return i
	}
	return -1
}

// readSentPack reads the index of the one pack in dir, written in store's
// object format. It refuses, from the index's header alone, a pack of more
// objects than content allows at sentObjectBytes each.
func (e *Engine) readSentPack(ctx context.Context, store, dir string, content uint64, limitErr error) (*sentPack, error) {
	format, err := e.git(ctx, store, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	p := &sentPack{hashSize: sha1.Size}
	if format == "sha256" {
		p.hashSize = sha256.Size
	}
	indexes, err := filesIn(dir, func(name string) bool { return strings.HasSuffix(name, ".idx") })
	if err != nil {
		return nil, err
	}
	if len(indexes) != 1 {
		return nil, fmt.Errorf("gitengine: the receive wrote %d pack indexes, not one", len(indexes))
	}
	f, err := os.Open(indexes[0])
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	header := make([]byte, 8+256*4)
	if _, err = io.ReadFull(r, header); err != nil {
		return nil, fmt.Errorf("gitengine: read the received pack's index: %w", err)
	}
	if !bytes.Equal(header[:8], []byte{0xff, 't', 'O', 'c', 0, 0, 0, 2}) {
		return nil, fmt.Errorf("gitengine: the received pack's index is not version 2")
	}
	count := uint64(binary.BigEndian.Uint32(header[len(header)-4:]))
	if most := content / sentObjectBytes; count > most {
		return nil, fmt.Errorf("%w: the session's VM sent %d objects, over the %d that the limit of %d bytes allows at %d bytes for each object",
			limitErr, count, most, content, sentObjectBytes)
	}
	p.ids = make([]byte, count*uint64(p.hashSize))
	if _, err = io.ReadFull(r, p.ids); err != nil {
		return nil, fmt.Errorf("gitengine: read the received pack's index: %w", err)
	}
	return p, nil
}

// checkSentBounds refuses what a VM sent, read with env, when it counts more
// than limit: sentObjectBytes for each object, the size of each object but
// a blob held's repository has, and every blob's with no repository.
func (e *Engine) checkSentBounds(ctx context.Context, store string, env []string, held heldContent, sent *sentPack, limit uint64, limitErr error) error {
	objects := uint64(sent.len())
	total := objects * sentObjectBytes
	var blobs []string
	sizes := make(map[string]uint64)
	flush := func() error {
		if len(blobs) == 0 {
			return nil
		}
		var lacks map[string]bool
		if !held.none() {
			var err error
			if lacks, err = e.lacked(ctx, held, blobs); err != nil {
				return unanswered(err, limitErr, limit)
			}
		}
		for _, id := range blobs {
			if held.none() || lacks[id] {
				total += sizes[id]
			}
		}
		blobs = blobs[:0]
		clear(sizes)
		return nil
	}
	err := e.gitStream(ctx, store, env, func(w io.Writer) error {
		for i := range sent.len() {
			if _, err := io.WriteString(w, sent.id(i)+"\n"); err != nil {
				return err
			}
		}
		return nil
	}, func(line string) error {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return fmt.Errorf("gitengine: size of a received object: unexpected %q", line)
		}
		size, err := strconv.ParseUint(fields[2], 10, 64)
		if err != nil {
			return fmt.Errorf("gitengine: size of a received object: %w", err)
		}
		if fields[1] != "blob" {
			total += size
			return nil
		}
		blobs = append(blobs, fields[0])
		sizes[fields[0]] = size
		if len(blobs) == guest.MaxHeldQuery {
			return flush()
		}
		return nil
	}, "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	if err != nil {
		return err
	}
	if err = flush(); err != nil {
		return err
	}
	if total > limit {
		return fmt.Errorf("%w: the session's VM sent %d objects counting %d bytes, %d for each object and the rest content the workspace repository does not have, over the limit of %d bytes",
			limitErr, objects, total, sentObjectBytes, limit)
	}
	return nil
}

// checkSentReached refuses sent, read with env, unless wants reach, where
// present does not, each of its objects the store lacks. A guest that lacks
// one of the present haves sends what that have reaches, which the store
// holds.
func (e *Engine) checkSentReached(ctx context.Context, store string, env []string, sent *sentPack, wants, present []string) error {
	reached := make([]bool, sent.len())
	err := e.gitStream(ctx, store, env, func(w io.Writer) error {
		for _, id := range wants {
			if _, err := io.WriteString(w, id+"\n"); err != nil {
				return err
			}
		}
		for _, id := range present {
			if _, err := io.WriteString(w, "^"+id+"\n"); err != nil {
				return err
			}
		}
		return nil
	}, func(id string) error {
		if i := sent.find(id); i >= 0 {
			reached[i] = true
		}
		return nil
	}, "rev-list", "--objects", "--no-object-names", "--stdin")
	if err != nil {
		return err
	}
	var unreached int
	err = e.gitStream(ctx, store, append(e.gitEnv(), "GIT_NO_REPLACE_OBJECTS=1"), func(w io.Writer) error {
		for i, ok := range reached {
			if ok {
				continue
			}
			if _, writeErr := io.WriteString(w, sent.id(i)+"\n"); writeErr != nil {
				return writeErr
			}
		}
		return nil
	}, func(line string) error {
		if strings.HasSuffix(line, " missing") {
			unreached++
		}
		return nil
	}, "cat-file", "--batch-check=%(objectname)")
	if err != nil {
		return err
	}
	if unreached > 0 {
		return fmt.Errorf("%w: the session's VM sent %d objects that %s does not reach", ErrInvalidObjectID, unreached, strings.Join(wants, " or "))
	}
	return nil
}

// gitStream runs git in dir with env, write writing its input while read
// takes each line of its output; an error from read stops git.
func (e *Engine) gitStream(ctx context.Context, dir string, env []string, write func(io.Writer) error, read func(string) error, args ...string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, append([]string{"-C", dir, "-c", "safe.directory=*"}, args...)...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	written := make(chan error, 1)
	go func() {
		w := bufio.NewWriter(stdin)
		writeErr := write(w)
		if writeErr == nil {
			writeErr = w.Flush()
		}
		_ = stdin.Close()
		written <- writeErr
	}()
	lines := bufio.NewScanner(stdout)
	var readErr error
	for lines.Scan() {
		if readErr = read(lines.Text()); readErr != nil {
			cancel()
			break
		}
	}
	if readErr == nil {
		readErr = lines.Err()
	}
	waitErr := cmd.Wait()
	writeErr := <-written
	switch {
	case readErr != nil:
		return readErr
	case waitErr != nil:
		return fmt.Errorf("gitengine: git %s: %w: %s", args[0], waitErr, strings.TrimSpace(stderr.String()))
	}
	return writeErr
}
