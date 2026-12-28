package envcopy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

const (
	pullEvery = time.Minute
	callLimit = 30 * time.Second
	// pullStall ends a request that brings nothing for so long; pullRetry
	// is the wait before the rest is asked for again, and pullTries how
	// often in a row that may bring nothing.
	pullStall = time.Minute
	pullRetry = 5 * time.Second
	pullTries = 5
	// brokenWait is how long an environment that did not unpack is left.
	brokenWait = time.Hour
	maxListing = 16 << 20
)

// Store is the machine's image store.
type Store interface {
	Tags(repo string) ([]string, error)
	Untag(ref string) error
	// Sweep deletes the disks nothing names or uses.
	Sweep() error
	UnpackBase(ctx context.Context, packed vmimage.PackedBase, ref string, r io.Reader) error
}

// Puller keeps a machine's store holding what its main server lists.
type Puller struct {
	client *http.Client
	server string
	store  Store
	// broken is until when an environment that did not unpack is left.
	broken map[string]time.Time
	// Removed, when set, reports whether an error says for certain that the
	// main server removed this machine: every copy is then deleted.
	Removed func(error) bool
	retry   time.Duration
	every   time.Duration
}

// NewPuller is a Puller that reaches the main server's service at server,
// as https://name, by client, which must bound no whole answer's time.
func NewPuller(client *http.Client, server string, store Store) *Puller {
	return &Puller{client: client, server: server, store: store, broken: map[string]time.Time{}, retry: pullRetry, every: pullEvery}
}

// Run pulls until ctx ends.
func (p *Puller) Run(ctx context.Context) {
	// A stop may have left a disk that no name was given yet.
	if err := p.store.Sweep(); err != nil {
		logPass("delete what a stop left of the saved environments", err)
	}
	tick := time.NewTicker(pullEvery)
	defer tick.Stop()
	for {
		err := p.Pull(ctx)
		if err != nil && p.Removed != nil && p.Removed(err) {
			err = Discard(p.store)
		}
		if err != nil && ctx.Err() == nil {
			logPass("copy the saved environments of the main machine", err)
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

// Discard deletes every copy of a saved environment in store that no VM
// uses. One that a VM uses goes at a later call.
func Discard(store Store) error {
	tags, err := store.Tags(repo)
	if err != nil {
		return err
	}
	for _, ref := range tags {
		err = errors.Join(err, store.Untag(ref))
	}
	return errors.Join(err, store.Sweep())
}

// Pull makes one pass: it copies what is listed and not held, one after
// another, and drops what is not listed any more before each and while one
// is copied. One that cannot be copied does not hold up the next.
func (p *Puller) Pull(ctx context.Context) error {
	var failed error
	tried := map[string]bool{}
	for {
		listed, held, err := p.sync(ctx)
		if err != nil {
			return errors.Join(failed, err)
		}
		next := slices.IndexFunc(listed, func(e vmimage.PackedBase) bool {
			return !tried[e.Digest] && !slices.Contains(held, e.Digest) && !time.Now().Before(p.broken[e.Digest])
		})
		if next < 0 {
			return failed
		}
		tried[listed[next].Digest] = true
		err = p.copy(ctx, listed[next])
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.As(err, new(*unanswered)):
			return errors.Join(failed, err)
		case err != nil:
			failed = errors.Join(failed, err)
		}
	}
}

// sync reads what is listed, reports what is held of it and drops the rest.
func (p *Puller) sync(ctx context.Context) (listed []vmimage.PackedBase, held []string, err error) {
	var listing Listing
	if err = p.call(ctx, http.MethodGet, ListPath, nil, &listing); err != nil {
		return nil, nil, err
	}
	tags, err := p.store.Tags(repo)
	if err != nil {
		return nil, nil, err
	}
	var drop []string
	for _, digest := range heldRefs(tags) {
		if slices.ContainsFunc(listing.Environments, func(e vmimage.PackedBase) bool { return e.Digest == digest }) {
			held = append(held, digest)
		} else {
			drop = append(drop, digest)
		}
	}
	// Reported first: no session is sent here for what is dropped next.
	if err = p.report(ctx, held); err != nil {
		return nil, nil, err
	}
	for _, digest := range drop {
		if err = p.store.Untag(Ref(digest)); err != nil {
			return nil, nil, err
		}
	}
	return listing.Environments, held, nil
}

// copy stores e, and gives up when it is not listed any more. While it runs
// it goes on dropping what is not.
func (p *Puller) copy(ctx context.Context, e vmimage.PackedBase) error {
	if err := e.Check(); err != nil {
		return err
	}
	copying, cancel := context.WithCancel(ctx)
	var syncing sync.WaitGroup
	syncing.Go(func() {
		tick := time.NewTicker(p.every)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
			case <-copying.Done():
				return
			}
			listed, _, err := p.sync(copying)
			if err == nil && !slices.ContainsFunc(listed, func(l vmimage.PackedBase) bool { return l.Digest == e.Digest }) {
				cancel()
			}
		}
	})
	body := &download{ctx: copying, puller: p, path: ListPath + "/" + e.Digest, size: e.PackedSize}
	err := p.store.UnpackBase(copying, e, Ref(e.Digest), body)
	body.close()
	if body.err != nil {
		err = body.err
	}
	dropped := copying.Err() != nil && ctx.Err() == nil
	cancel()
	syncing.Wait()
	switch {
	case err == nil, dropped, errors.Is(body.err, errNotPacked):
		return nil
	case body.err == nil && !errors.As(err, new(*disk.Shortage)):
		// It came whole and is not what was listed.
		p.broken[e.Digest] = time.Now().Add(brokenWait)
	}
	return err
}

func (p *Puller) report(ctx context.Context, held []string) error {
	return p.call(ctx, http.MethodPost, HeldPath, Held{Digests: held}, nil)
}

func (p *Puller) call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.server+path, body)
	if err != nil {
		return err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return answered(method, path, resp)
	}
	if out == nil {
		return nil
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, maxListing)).Decode(out); err != nil {
		return fmt.Errorf("read the answer to %s %s: %w", method, path, err)
	}
	return nil
}

func answered(method, path string, resp *http.Response) error {
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, bytes.TrimSpace(said))
}

// unanswered is a request the main server did not answer: what is asked next
// would not be answered either.
type unanswered struct{ error }

func (e *unanswered) Unwrap() error { return e.error }

var errNotPacked = errors.New("the main machine has not packed it yet")

// download reads one packed environment, asking for the rest again where the
// connection was cut. It holds nothing until the first Read.
type download struct {
	ctx    context.Context
	puller *Puller
	path   string
	size   int64

	at     int64
	body   io.ReadCloser
	cancel context.CancelFunc
	stall  *time.Timer
	tries  int
	err    error
}

func (d *download) Read(b []byte) (int, error) {
	for d.err == nil && d.at < d.size {
		if d.body == nil {
			if err := d.open(); err != nil {
				d.again(err)
				continue
			}
		}
		d.stall.Reset(pullStall)
		n, err := d.body.Read(b[:min(int64(len(b)), d.size-d.at)])
		d.stall.Stop()
		if n > 0 {
			d.at += int64(n)
			d.tries = 0
			return n, nil
		}
		if err != nil {
			d.close()
			d.again(err)
		}
	}
	if d.err != nil {
		return 0, d.err
	}
	return 0, io.EOF
}

// again waits before the next request, or gives up with err.
func (d *download) again(err error) {
	d.tries++
	if errors.Is(err, errNotPacked) || d.tries >= pullTries {
		d.err = err
		return
	}
	select {
	case <-time.After(d.puller.retry):
	case <-d.ctx.Done():
		d.err = d.ctx.Err()
	}
}

func (d *download) open() error {
	ctx, cancel := context.WithCancel(d.ctx)
	stall := time.AfterFunc(pullStall, cancel)
	fail := func(err error) error {
		stall.Stop()
		cancel()
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.puller.server+d.path, nil)
	if err != nil {
		return fail(err)
	}
	want := http.StatusOK
	if d.at > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(d.at, 10)+"-")
		want = http.StatusPartialContent
	}
	resp, err := d.puller.client.Do(req)
	if err != nil {
		return fail(&unanswered{err})
	}
	if resp.StatusCode != want {
		err = answered(http.MethodGet, d.path, resp)
		if resp.StatusCode == http.StatusNotFound {
			err = errNotPacked
		}
		_ = resp.Body.Close()
		return fail(err)
	}
	d.body, d.cancel, d.stall = resp.Body, cancel, stall
	return nil
}

func (d *download) close() {
	if d.body == nil {
		return
	}
	d.stall.Stop()
	d.cancel()
	_ = d.body.Close()
	d.body = nil
}
