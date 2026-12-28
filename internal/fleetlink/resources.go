package fleetlink

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"

	resources "github.com/cloudfield-ai/cloudfield/wire/resources/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// Observer reads this machine's resources when the fleet service asks.
type Observer interface {
	// Observe takes one reading and returns when ctx ends. Only its
	// sample leaves the machine, never its error.
	Observe(ctx context.Context) (resources.Sample, error)
	// Reset drops what Observe keeps between readings. It is called when
	// a subscription starts or ends, when a new demand period starts and
	// when demand has stopped, and never while Observe runs.
	Reset()
}

// A subscription that ended is made again after resourceRetryMin, twice as
// long after each that did not last resourceRetryMax, and resourceDenied
// after the service denied this worker. resourceIdle without a demand
// ends a demand period, and observations start no closer than resourceGap.
var (
	resourceRetryMin = time.Second
	resourceRetryMax = time.Minute
	resourceDenied   = 5 * time.Minute
	resourceIdle     = 10 * time.Second
	resourceGap      = time.Second
)

// maxChallengeLife is the longest a demand's challenge may last.
const maxChallengeLife = 5 * time.Second

const demandMediaType = "application/x-ndjson"

// resubscribe is an error after which the subscription no longer stands.
type resubscribe struct{ error }

func (r resubscribe) Unwrap() error { return r.error }

type resourceStream struct {
	dataDir  string
	key      ed25519.PrivateKey
	observer Observer
}

// subscription is what one connection's proofs are bound to.
type subscription struct {
	id          string
	endpoint    Endpoint
	worker      string
	operator    string
	cellID      string
	certificate string
	digest      string
}

// demand is one line of the stream, with the end of its challenge on this
// machine: its expiry, or its length after it arrived when that is sooner.
type demand struct {
	resources.Demand
	deadline time.Time
}

// ServeResources subscribes this worker to the fleet service's demand for
// resource observations and answers each demand with one signed reading
// of o, until ctx ends. It reads nothing of the machine without a demand.
// It uses the endpoint, worker id, key and machine certificate of the
// fleet join under dataDir, as they are at each use.
func ServeResources(ctx context.Context, dataDir string, o Observer) error {
	if _, err := ReadJoined(dataDir); err != nil {
		return err
	}
	key, err := loadKey(dataDir)
	if err != nil {
		return err
	}
	s := &resourceStream{dataDir: dataDir, key: key, observer: o}
	wait := resourceRetryMin
	for {
		started := time.Now()
		err = s.subscribe(ctx)
		if ctx.Err() != nil {
			return nil
		}
		pause := wait
		var refusal *Refusal
		switch {
		case errors.As(err, &refusal) && refusal.Status == http.StatusForbidden:
			pause = resourceDenied
		case time.Since(started) >= resourceRetryMax:
			pause, wait = resourceRetryMin, resourceRetryMin
		default:
			wait = min(2*wait, resourceRetryMax)
		}
		slog.Warn("fleet resources: the subscription ended", "error", err, "again_in", pause)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
	}
}

func newResourceID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func isResourceID(s string) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(s) == 43 && len(b) == 32
}

// subscribe opens one subscription and answers its demands until the
// stream ends, the worker's credential changes or ctx ends.
func (s *resourceStream) subscribe(ctx context.Context) error {
	j, err := ReadJoined(s.dataDir)
	if err != nil {
		return err
	}
	client, err := j.Client()
	if err != nil {
		return err
	}
	c, err := j.machineCertificate(j.MachineCertificate, s.key.Public().(ed25519.PublicKey), j.WorkerID, time.Now())
	if err != nil {
		return err
	}
	id, err := newResourceID()
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(j.MachineCertificate))
	sub := subscription{id: id, endpoint: j.Endpoint, worker: c.WorkerID, operator: c.Operator, cellID: c.CellID,
		certificate: j.MachineCertificate, digest: hex.EncodeToString(sum[:])}
	proof, err := seal(s.key, signed.WorkerResourceSubscribe, resources.SubscribeProof{Version: resources.Version, Operator: sub.operator, CellID: sub.cellID,
		WorkerID: sub.worker, CertificateSHA256: sub.digest, SubscriptionID: sub.id, IssuedAt: signed.At(time.Now())})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The stream outlives the client's limit on one call. Only the wait
	// for its headers is held to that limit.
	stream := *client
	stream.Timeout = 0
	headers := time.AfterFunc(requestTimeout, cancel)
	resp, err := resourcePost(ctx, &stream, sub.endpoint, resources.DemandPath, resources.MaxSubscribeRequest, resources.SubscribeRequest{WorkerID: sub.worker, Proof: proof})
	headers.Stop()
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck // the stream is dropped
	if resp.StatusCode != http.StatusOK {
		return &Refusal{Status: resp.StatusCode}
	}
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != demandMediaType {
		return fmt.Errorf("the fleet service answered the subscription as %q, not %s", resp.Header.Get("Content-Type"), demandMediaType)
	}

	// Only the newest demand waits: an older one is near the end of its
	// challenge.
	demands := make(chan demand, 1)
	var streamErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		// A stream that ended cancels the observation and the post under way.
		defer cancel()
		r := bufio.NewReaderSize(resp.Body, resources.MaxDemandLine)
		for {
			line, readErr := r.ReadSlice('\n')
			if errors.Is(readErr, bufio.ErrBufferFull) {
				readErr = fmt.Errorf("a demand is over %d bytes", resources.MaxDemandLine)
			}
			if readErr != nil {
				streamErr = fmt.Errorf("the demand stream ended: %w", readErr)
				return
			}
			d, lineErr := sub.demand(line[:len(line)-1], time.Now())
			if lineErr != nil {
				streamErr = lineErr
				return
			}
			select {
			case <-demands:
			default:
			}
			demands <- d
		}
	}()
	// By the time Reset runs the reader has stopped and no Observe runs.
	defer s.observer.Reset()
	defer func() {
		cancel()
		<-done
	}()

	var period string
	var last time.Time
	idle := time.NewTimer(resourceIdle)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			<-done
			return streamErr
		case <-idle.C:
			if period != "" {
				s.observer.Reset()
				period = ""
			}
			if _, err = s.current(sub); err != nil {
				return err
			}
			idle.Reset(resourceIdle)
		case d := <-demands:
			// A challenge that ended on the way or while it waited is not
			// observed for.
			if !time.Now().Before(d.deadline) || time.Since(last) < resourceGap {
				continue
			}
			last = time.Now()
			if d.DemandID != period {
				s.observer.Reset()
				period = d.DemandID
			}
			err = s.answer(ctx, client, sub, d)
			idle.Reset(resourceIdle)
			var again resubscribe
			if errors.As(err, &again) {
				return err
			}
			if err != nil && ctx.Err() == nil {
				slog.Warn("fleet resources: a demand was not answered", "error", err)
			}
		}
	}
}

// demand reads one line of the stream as a demand of this subscription.
func (sub subscription) demand(line []byte, now time.Time) (demand, error) {
	var d resources.Demand
	if err := signed.Decode(line, &d); err != nil {
		return demand{}, fmt.Errorf("a demand: %w", err)
	}
	life := d.NotAfter.Sub(d.IssuedAt.Time)
	switch {
	case d.Version != resources.Version:
		return demand{}, fmt.Errorf("a demand is version %d and this machine reads %d", d.Version, resources.Version)
	case d.WorkerID != sub.worker || d.SubscriptionID != sub.id:
		return demand{}, errors.New("a demand is for another worker or subscription")
	case !isResourceID(d.DemandID) || !isResourceID(d.Challenge):
		return demand{}, errors.New("a demand's id or challenge is not 32 bytes in unpadded base64url")
	case life <= 0 || life > maxChallengeLife:
		return demand{}, fmt.Errorf("a demand's challenge lasts %s, not up to %s", life, maxChallengeLife)
	case now.Before(d.IssuedAt.Add(-signed.ClockTolerance)):
		return demand{}, fmt.Errorf("a demand is issued at %s, after this machine's clock (%s)", d.IssuedAt.Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	deadline := now.Add(life)
	if d.NotAfter.Before(deadline) {
		deadline = d.NotAfter.Time
	}
	return demand{Demand: d, deadline: deadline}, nil
}

// answer takes one reading for d and posts it, inside the life of d's
// challenge. A reading that failed or is not one the protocol carries is
// not sent, and neither is anything about it.
func (s *resourceStream) answer(ctx context.Context, client *http.Client, sub subscription, d demand) error {
	ctx, cancel := context.WithDeadline(ctx, d.deadline)
	defer cancel()
	if _, err := s.current(sub); err != nil {
		return err
	}
	sample, err := s.observer.Observe(ctx)
	if err != nil {
		return fmt.Errorf("observe: %w", err)
	}
	if err = checkSample(sample, sub.worker); err != nil {
		return err
	}
	// The credential may have changed while the reading was taken.
	j, err := s.current(sub)
	if err != nil {
		return err
	}
	// The deny list wins over an assignment that still stands. The
	// observer may keep the list of teams, so a copy is cut.
	if j.DenyList != nil {
		sample.Teams = slices.DeleteFunc(slices.Clone(sample.Teams), func(t resources.Team) bool {
			return slices.Contains(j.DenyList.Teams, t.TeamID)
		})
	}
	raw, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	proof, err := seal(s.key, signed.WorkerResourceSample, resources.SampleProof{Version: resources.Version, Operator: sub.operator, CellID: sub.cellID,
		WorkerID: sub.worker, CertificateSHA256: sub.digest, SubscriptionID: sub.id, DemandID: d.DemandID, Challenge: d.Challenge,
		SampleSHA256: hex.EncodeToString(sum[:]), IssuedAt: signed.At(time.Now())})
	if err != nil {
		return err
	}
	resp, err := resourcePost(ctx, client, sub.endpoint, resources.SamplePath, resources.MaxSampleRequest, resources.SampleRequest{WorkerID: sub.worker, Proof: proof, Sample: raw})
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusForbidden:
		return resubscribe{&Refusal{Status: resp.StatusCode}}
	}
	return &Refusal{Status: resp.StatusCode}
}

// current returns what this machine holds of its fleet now, while the
// credential sub was made with is the one it holds and can check.
func (s *resourceStream) current(sub subscription) (*Joined, error) {
	j, err := ReadJoined(s.dataDir)
	if err != nil {
		return nil, resubscribe{err}
	}
	if j.Endpoint != sub.endpoint || j.WorkerID != sub.worker || j.MachineCertificate != sub.certificate {
		return nil, resubscribe{errors.New("this machine's fleet credential changed")}
	}
	if _, err = j.machineCertificate(j.MachineCertificate, s.key.Public().(ed25519.PublicKey), j.WorkerID, time.Now()); err != nil {
		return nil, resubscribe{err}
	}
	return j, nil
}

// checkSample requires distinct team keys and VM ids unique within a team.
func checkSample(s resources.Sample, worker string) error {
	switch {
	case s.Version != resources.Version || s.CPUWindowMS != resources.CPUWindowMS:
		return fmt.Errorf("the observation is version %d over %d ms, not %d over %d ms", s.Version, s.CPUWindowMS, resources.Version, resources.CPUWindowMS)
	case s.WorkerID != worker:
		return errors.New("the observation is of another worker")
	case s.SampledAt.IsZero():
		return errors.New("the observation has no time")
	case s.Teams == nil:
		return errors.New("the observation has no list of teams")
	}
	teams := map[string]bool{}
	for _, t := range s.Teams {
		key := teamkey.Key(t.TeamID)
		if !key.Valid() || key == teamkey.Local || teams[t.TeamID] || t.VMs == nil {
			return errors.New("a team in the observation has an invalid key, is listed twice or has no list of VMs")
		}
		teams[t.TeamID] = true
		vms := map[string]bool{}
		for _, vm := range t.VMs {
			if workerv1.CheckID(vm.VMID) != nil || vms[vm.VMID] || (vm.State != "awake" && vm.State != "paused" && vm.State != "stopped") {
				return errors.New("a VM in the observation has no VM id, is listed twice in its team or has a state that is not awake, paused or stopped")
			}
			vms[vm.VMID] = true
		}
	}
	return nil
}

// resourcePost sends req to path and returns the answer's status and
// headers with its body unread.
func resourcePost(ctx context.Context, client *http.Client, e Endpoint, path string, limit int, req any) (*http.Response, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if len(body) > limit {
		return nil, fmt.Errorf("the request to %s is %d bytes, limit %d", path, len(body), limit)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	return client.Do(r)
}
