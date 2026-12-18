package sharedhost

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// The paths a worker posts its batches to on its collector, and the most
// one request holds. wire/docs/worker-batches.md describes the exchange.
const (
	FlowsPath       = "/v1/worker/flows"
	EventsPath      = "/v1/worker/events"
	MaxBatchRequest = 1 << 20
)

// ErrRejected is in the error of a batch the collector will take at no
// later try. The Outbox drops such a batch and counts it as lost.
var ErrRejected = errors.New("the collector rejected the batch")

// Identity is who a worker signs a batch as: its id, its machine
// certificate as it received it, and the key the certificate names.
type Identity struct {
	WorkerID           string
	MachineCertificate string
	Key                ed25519.PrivateKey
}

// batchPayload is the payload of a worker-batch.
type batchPayload struct {
	Version           int         `json:"version"`
	WorkerID          string      `json:"worker_id"`
	CertificateSHA256 string      `json:"certificate_sha256"`
	Route             string      `json:"route"`
	BatchID           string      `json:"batch_id"`
	IssuedAt          signed.Time `json:"issued_at"`
	RecordsSHA256     string      `json:"records_sha256"`
}

// Collector is the Sink that posts batches to a collector service, for
// one worker. A machine that joins again is another worker to the
// collector, which tells a batch sent twice by its worker and its ID: what
// the worker before queued must not leave under the new one's name. Each
// join has a Collector and an Outbox of its own.
type Collector struct {
	client   *http.Client
	origin   string
	workerID string
	identity func() (Identity, error)
	now      func() time.Time
}

// NewCollector reaches the collector at endpoint, by its pinned key, and
// nowhere else, as the worker workerID. identity is asked at each send,
// so a renewed certificate is used from the next one; a send under
// another worker's ID is refused before anything is sent.
func NewCollector(endpoint fleetlink.Endpoint, workerID string, identity func() (Identity, error)) (*Collector, error) {
	if workerID == "" {
		return nil, errors.New("shared host: the collector: no worker ID")
	}
	client, err := endpoint.Client()
	if err != nil {
		return nil, fmt.Errorf("shared host: the collector: %w", err)
	}
	return &Collector{client: client, origin: strings.TrimRight(endpoint.URL, "/"), workerID: workerID, identity: identity, now: time.Now}, nil
}

func (c *Collector) Flows(ctx context.Context, b Batch) error  { return c.post(ctx, FlowsPath, b) }
func (c *Collector) Events(ctx context.Context, b Batch) error { return c.post(ctx, EventsPath, b) }

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// request is the body that carries b to route, signed now. Each try signs
// again, so a batch that waited is not refused as old; its ID, its route
// and its records stay as they were.
func (c *Collector) request(route string, b Batch) ([]byte, error) {
	id, err := c.identity()
	if err != nil {
		return nil, err
	}
	if id.WorkerID != c.workerID {
		return nil, fmt.Errorf("the machine is worker %q now, and this batch is worker %q's", id.WorkerID, c.workerID)
	}
	payload, err := json.Marshal(batchPayload{
		Version: 1, WorkerID: id.WorkerID, CertificateSHA256: sha256Hex([]byte(id.MachineCertificate)),
		Route: route, BatchID: b.ID, IssuedAt: signed.At(c.now()), RecordsSHA256: sha256Hex(b.Body),
	})
	if err != nil {
		return nil, err
	}
	batch, err := signed.Seal(id.Key, signed.WorkerBatch, payload)
	if err != nil {
		return nil, err
	}
	certificate, err := json.Marshal(id.MachineCertificate)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	body.WriteString(`{"machine_certificate":`)
	body.Write(certificate)
	body.WriteString(`,"batch":"` + batch + `","records":`)
	body.Write(b.Body)
	body.WriteByte('}')
	if body.Len() > MaxBatchRequest {
		return nil, fmt.Errorf("%w: the request is %d bytes, limit %d", ErrRejected, body.Len(), MaxBatchRequest)
	}
	return body.Bytes(), nil
}

func (c *Collector) post(ctx context.Context, route string, b Batch) error {
	body, err := c.request(route, b)
	if err != nil {
		return fmt.Errorf("shared host: batch %s for %s: %w", b.ID, route, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+route, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("shared host: batch %s for %s: %w", b.ID, route, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("shared host: batch %s: %w", b.ID, err)
	}
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusBadRequest, http.StatusConflict:
		return fmt.Errorf("shared host: batch %s to %s: %w: HTTP %d %q", b.ID, route, ErrRejected, resp.StatusCode, said)
	}
	return fmt.Errorf("shared host: batch %s to %s: the collector answered HTTP %d %q", b.ID, route, resp.StatusCode, said)
}
