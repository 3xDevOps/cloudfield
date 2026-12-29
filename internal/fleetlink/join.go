package fleetlink

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Credential is the one proof a worker joins with.
type Credential struct {
	// Token is a join token.
	Token string
	// IdentityDocument and IdentitySignature are the supplier's signed
	// description of this instance, byte for byte as the supplier served
	// them.
	IdentityDocument  []byte
	IdentitySignature []byte
}

// loadKey returns this machine's key, the one a host dials its server
// with, creating it when there is none.
func loadKey(dataDir string) (ed25519.PrivateKey, error) {
	path := hostlink.KeyPath(dataDir)
	if _, err := sshd.LoadOrCreateHostKey(path); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	parsed, err := ssh.ParseRawPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	key, ok := parsed.(*ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s is not an Ed25519 key", path)
	}
	return *key, nil
}

// A join whose answer did not arrive is sent again, joinRetry apart, until
// joinBudget has passed since the first.
var (
	joinBudget = 2 * time.Minute
	joinRetry  = 5 * time.Second
)

// Join joins the fleet service at e with cred and writes what `host serve`
// reports under. Nothing of cred is sent before the service has shown the
// pinned key. The service spends the credential when it answers, so an
// answer this machine cannot accept is not retried with it. A join the
// service did not answer, or answered that it cannot take now, is sent
// again with the same key and credential, which the service answers as it
// did the first time; any other refusal ends the join. One join of dataDir
// runs at a time, and none beside a server's link or a drain a fleet
// ordered for an earlier registration.
func Join(ctx context.Context, dataDir string, e Endpoint, cred Credential, now time.Time) (*Joined, error) {
	if err := hostlink.RefuseServerDataDir(dataDir); err != nil {
		return nil, err
	}
	unlock, err := LockJoin(dataDir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return join(ctx, dataDir, e, cred, now, false)
}

// enrolToken is the credential of an Enrol. It is no secret: the server
// knows the machine by the key of the link the call comes on.
const enrolToken = "joined-host"

// Enrol is Join for a host of a Cloudfield server: that server, which the
// host reaches through dialer at address, the one it joined, and knows by
// serverKey, its SSH host key, is the whole fleet service. A machine that
// is enrolled already gets what it has.
func Enrol(ctx context.Context, dataDir, address string, serverKey ed25519.PublicKey, dialer Dialer, now time.Time) (*Joined, error) {
	unlock, err := LockJoin(dataDir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	have, err := ReadJoined(dataDir)
	if err == nil && have.OfServer {
		return have, nil
	}
	spki, err := x509.MarshalPKIXPublicKey(serverKey)
	if err != nil {
		return nil, fmt.Errorf("the server's host key: %w", err)
	}
	sum := sha256.Sum256(spki)
	e := Endpoint{URL: "https://" + address, Pin: pinPrefix + base64.RawURLEncoding.EncodeToString(sum[:]), Dialer: dialer}
	return join(ctx, dataDir, e, Credential{Token: enrolToken}, now, true)
}

// join is Join and Enrol under the join lock. ofServer says the service is
// the server this machine is a host of.
func join(ctx context.Context, dataDir string, e Endpoint, cred Credential, now time.Time, ofServer bool) (*Joined, error) {
	link, err := hostlink.ReadLink(dataDir)
	switch {
	case ofServer && err != nil:
		return nil, err
	case ofServer && e.URL != "https://"+link.Primary:
		return nil, fmt.Errorf("this machine joined the server at %s meanwhile, not %s", link.Primary, e.URL)
	case ofServer:
	case err == nil:
		return nil, fmt.Errorf("this machine is a host of one Cloudfield server (%s) and cannot also join a fleet: use another machine", hostlink.LinkPath(dataDir))
	case !errors.Is(err, hostlink.ErrNotJoined):
		return nil, fmt.Errorf("cannot tell whether this machine is a host of a Cloudfield server, so it does not join a fleet: %w", err)
	}
	have, err := ReadJoined(dataDir)
	if err == nil {
		return nil, fmt.Errorf("this machine already joined the fleet at %s as worker %s", have.URL, have.WorkerID)
	}
	if !errors.Is(err, ErrNotJoined) {
		return nil, err
	}
	// The mark is kept: it may stand for work the machine still holds. A
	// new registration would report it under an order it was never sent.
	mark, err := ReadDrain(dataDir)
	if err != nil {
		return nil, fmt.Errorf("cannot tell whether an earlier registration of this machine left a drain, so it does not join a fleet: %w", err)
	}
	if mark != nil && mark.OrderID != "" {
		return nil, fmt.Errorf("%s holds a drain that a fleet ordered (order %q) for an earlier registration of this machine: it joins no fleet from this data directory", drainPath(dataDir), mark.OrderID)
	}
	hasToken, hasIdentity := cred.Token != "", len(cred.IdentityDocument) > 0 || len(cred.IdentitySignature) > 0
	if hasToken == hasIdentity || (hasIdentity && (len(cred.IdentityDocument) == 0 || len(cred.IdentitySignature) == 0)) {
		return nil, errors.New("a join needs exactly one of a join token and a signed identity document")
	}
	client, err := e.Client()
	if err != nil {
		return nil, err
	}
	key, err := loadKey(dataDir)
	if err != nil {
		return nil, err
	}
	public := key.Public().(ed25519.PublicKey)
	req := fleet.JoinRequest{Version: fleet.Version, PublicKey: encodeKey(public), Token: cred.Token}
	credential := sha256.Sum256([]byte(cred.Token))
	if hasIdentity {
		req.IdentityDocument = base64.RawURLEncoding.EncodeToString(cred.IdentityDocument)
		req.IdentitySignature = base64.RawURLEncoding.EncodeToString(cred.IdentitySignature)
		credential = sha256.Sum256(cred.IdentityDocument)
	}
	spent := func(err error) error {
		if ofServer {
			return fmt.Errorf("this machine cannot accept what the server at %s enrolled it with: %w", e.URL, err)
		}
		return fmt.Errorf("the fleet service at %s answered the join, so the token or identity is spent, but this machine cannot accept the answer: %w", e.URL, err)
	}
	var reply fleet.JoinReply
	for first, started := now, time.Now(); ; {
		// The proof is dated for each try, so a late one is not too old.
		now = first.Add(time.Since(started))
		if req.Proof, err = seal(key, signed.WorkerJoin, fleet.WorkerJoin{Version: fleet.Version, PublicKey: req.PublicKey, CredentialSHA256: hex.EncodeToString(credential[:]), IssuedAt: signed.At(now)}); err != nil {
			return nil, err
		}
		if err = e.post(ctx, client, fleet.JoinPath, req, &reply, nil); err == nil {
			break
		}
		var undecoded unread
		if errors.As(err, &undecoded) {
			return nil, spent(err)
		}
		var refusal *Refusal
		var lost unanswered
		unavailable := errors.As(err, &refusal) && refusal.Status == http.StatusServiceUnavailable
		if !unavailable && (!errors.As(err, &lost) || errors.Is(err, errWrongKey) || errors.Is(err, hostlink.ErrNoFleet)) {
			return nil, fmt.Errorf("join %s: %w", e.URL, err)
		}
		if time.Since(started)+joinRetry > joinBudget {
			return nil, fmt.Errorf("join %s: no answer in %s, the last error: %w", e.URL, joinBudget, err)
		}
		slog.Warn("fleet join: no answer, trying again with the same key", "error", err)
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("join %s: %w", e.URL, ctx.Err())
		case <-time.After(joinRetry):
		}
	}
	j := &Joined{Endpoint: e, WorkerID: reply.WorkerID, trust: trust{Anchor: reply.OperatorAnchor}, MachineCertificate: reply.MachineCertificate, Settings: reply.Settings, OfServer: ofServer}
	switch {
	case !ofServer:
	case !j.own():
		return nil, spent(fmt.Errorf("it named the profile %q, and a host of one server is under %q", reply.Settings.Profile, hostprobe.ProfileOwn))
	case link.HostID != "" && reply.WorkerID != link.HostID:
		return nil, spent(fmt.Errorf("it named this machine %q, and the server lists it as host %q", reply.WorkerID, link.HostID))
	}
	if !fleet.ValidWorkerID(reply.WorkerID) {
		return nil, spent(fmt.Errorf("worker id %q is not 1 to 63 lowercase letters, digits and dashes", reply.WorkerID))
	}
	for _, token := range reply.KeyCertificates {
		if err = j.addKeyCertificate(token); err != nil {
			return nil, spent(err)
		}
	}
	cert, err := j.machineCertificate(reply.MachineCertificate, public, reply.WorkerID, now)
	if err != nil {
		return nil, spent(err)
	}
	j.Operator, j.CellID = cert.Operator, cert.CellID
	if err = j.checkScopes(); err != nil {
		return nil, spent(err)
	}
	if err := os.Remove(statusPath(dataDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, spent(err)
	}
	if err := j.save(dataDir); err != nil {
		return nil, spent(err)
	}
	return j, nil
}

// AWSMetadata is where an AWS instance reads its own metadata.
const AWSMetadata = "http://169.254.169.254"

// AWSIdentity reads this instance's identity document and the RSA
// signature over it (PKCS #1 v1.5 with SHA-256) from the instance metadata
// service at base, with a session token (version 2 of the service). The
// service gives the signature in base64, in lines.
func AWSIdentity(ctx context.Context, base string) (Credential, error) {
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	fetch := func(method, path, header, value string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, base+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set(header, value)
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("read the instance metadata at %s: %w", path, err)
		}
		defer resp.Body.Close() //nolint:errcheck // read below
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("read the instance metadata at %s: HTTP %d", path, resp.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, fleet.MaxRequest))
		if err != nil {
			return nil, fmt.Errorf("read the instance metadata at %s: %w", path, err)
		}
		return b, nil
	}
	session, err := fetch(http.MethodPut, "/latest/api/token", "X-aws-ec2-metadata-token-ttl-seconds", "60")
	if err != nil {
		return Credential{}, err
	}
	var cred Credential
	if cred.IdentityDocument, err = fetch(http.MethodGet, "/latest/dynamic/instance-identity/document", "X-aws-ec2-metadata-token", string(session)); err != nil {
		return Credential{}, err
	}
	encoded, err := fetch(http.MethodGet, "/latest/dynamic/instance-identity/signature", "X-aws-ec2-metadata-token", string(session))
	if err != nil {
		return Credential{}, err
	}
	if cred.IdentitySignature, err = base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(encoded)), "")); err != nil {
		return Credential{}, fmt.Errorf("the instance metadata's identity signature is not base64: %w", err)
	}
	return cred, nil
}
