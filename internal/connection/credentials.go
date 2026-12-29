package connection

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
)

type SignInStore interface {
	GetConnection(context.Context, domain.MemberID, string) (domain.Connection, error)
	GetConnectionMember(context.Context, domain.MemberID, string, int64) (domain.ConnectionMember, error)
	SignInConnection(context.Context, domain.MemberID, string, int64, string, string, ...domain.ConnectionTool) (domain.ConnectionMember, error)
	SignOutConnection(context.Context, domain.MemberID, string, string) error
	ConnectionNeedsSignIn(context.Context, domain.MemberID, domain.ConnectionMember) error
	ConnectionFiles(context.Context) ([]domain.Connection, []domain.ConnectionMember, error)
}

type Probe func(context.Context, domain.MemberID, domain.Connection, func(context.Context) error, mcp.Transport) ([]Tool, error)

type Person struct {
	Member                         domain.MemberID
	Device                         domain.DeviceID
	Origin, Peer, Node, Login, Tab string
}

type owner struct {
	member domain.MemberID
	id     string
}

type lifetime struct {
	generation int64
	epoch      string
	ctx        context.Context
	cancel     context.CancelFunc
	rotation   ctxlock.Mutex
	refreshing bool
}

type SignIns struct {
	store       SignInStore
	net         network
	probe       Probe
	mu          sync.Mutex
	directory   *os.File
	pending     map[owner]*attempt
	live        map[owner]*lifetime
	registering ctxlock.Mutex
}

type registration struct {
	Issuer        string `json:"issuer"`
	Resource      string `json:"resource"`
	ClientID      string `json:"client_id"`
	ClientSecret  string `json:"client_secret,omitempty"`
	TokenEndpoint string `json:"token_endpoint"`
	AuthMethod    string `json:"auth_method"`
	RedirectURI   string `json:"redirect_uri"`
}

type credential struct {
	clientSecret, code, verifier string
	Member                       domain.MemberID `json:"member"`
	Connection                   string          `json:"connection"`
	Generation                   int64           `json:"generation"`
	Epoch                        string          `json:"epoch"`
	Registration                 string          `json:"registration,omitempty"`
	Access                       string          `json:"access"`
	Refresh                      string          `json:"refresh,omitempty"`
	Expiry                       time.Time       `json:"expiry,omitzero"`
	Scope                        []string        `json:"scope"`
	Rotating                     bool            `json:"rotating,omitempty"`
}

var (
	errStorage = refusal("credential storage", "unavailable")
	errBinding = refusal("connection", "changed")
	errExpired = refusal("sign-in", "expired")
	bearer     = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)
)

func OpenSignIns(ctx context.Context, dataDir string, store SignInStore, probe Probe) (*SignIns, error) {
	dir := filepath.Join(dataDir, "connections")
	if dataDir == "" || store == nil || os.MkdirAll(dir, 0700) != nil {
		return nil, errStorage
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, errStorage
	}
	d, err := os.Open(dir)
	if err != nil {
		return nil, errStorage
	}
	if syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		_ = d.Close()
		return nil, refusal("credential storage", "busy")
	}
	s := &SignIns{store: store, probe: probe, directory: d, pending: map[owner]*attempt{}, live: map[owner]*lifetime{}}
	if err := s.Reconcile(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *SignIns) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directory == nil {
		return nil
	}
	for k := range s.live {
		s.revoke(k)
	}
	for k := range s.pending {
		s.drop(k)
	}
	err := s.directory.Close()
	s.directory = nil
	if err != nil {
		return errStorage
	}
	return nil
}

func (s *SignIns) revoke(k owner) {
	if session := s.live[k]; session != nil {
		session.cancel()
		delete(s.live, k)
	}
}

func (s *SignIns) drop(k owner) {
	if a := s.pending[k]; a != nil {
		a.cancel()
		a.timer.Stop()
		delete(s.pending, k)
	}
}

func (s *SignIns) RemoveMember(ctx context.Context, member domain.MemberID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.pending {
		if k.member == member {
			s.drop(k)
		}
	}
	for k := range s.live {
		if k.member == member {
			s.revoke(k)
		}
	}
	return s.reconcile(ctx)
}

func digest(value any) string {
	data, _ := json.Marshal(value)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func OAuthDigest(options OAuthConfig) string { return digest(options) }
func memberFile(m domain.ConnectionMember) string {
	return "member-" + digest([]any{m.MemberID, m.ConnectionID, m.Generation, m.Epoch})
}

func configFile(c domain.Connection) string {
	return "config-" + digest([]any{c.ID, c.Generation, c.OAuthDigest, c.Endpoint})
}

func (s *SignIns) path(name string) string { return filepath.Join(s.directory.Name(), name) }

func (s *SignIns) write(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil || selfupdate.WriteFileAtomic(s.path(name), data) != nil {
		return errStorage
	}
	return nil
}

func (s *SignIns) read(name string, v any) error {
	info, err := os.Lstat(s.path(name))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 1<<20 {
		return errStorage
	}
	data, err := os.ReadFile(s.path(name))
	if err != nil || json.Unmarshal(data, v) != nil {
		return errStorage
	}
	return nil
}

func (s *SignIns) erase(name string) error {
	if err := os.Remove(s.path(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errStorage
	}
	return nil
}

func (s *SignIns) Reconcile(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reconcile(ctx)
}

func (s *SignIns) reconcile(ctx context.Context) error {
	if s.directory == nil {
		return errStorage
	}
	cs, ms, err := s.store.ConnectionFiles(ctx)
	if err != nil {
		return errStorage
	}
	keep := map[string]bool{}
	configs := map[string]domain.Connection{}
	for _, c := range cs {
		if !c.Disabled {
			configs[c.ID] = c
		}
		if c.AuthKind == "oauth" {
			keep[configFile(c)] = true
		}
	}
	active := map[owner]string{}
	for _, m := range ms {
		c, ok := configs[m.ConnectionID]
		if !ok || c.Generation != m.Generation || m.State != "active" {
			continue
		}
		key := owner{m.MemberID, c.ID}
		if c.AuthKind != "none" {
			if l := s.live[key]; l != nil && l.epoch == m.Epoch && l.refreshing {
				active[key] = m.Epoch
				keep[memberFile(m)] = true
				continue
			}
			rec, readErr := s.readMember(m)
			if readErr != nil {
				if s.store.ConnectionNeedsSignIn(ctx, m.MemberID, m) != nil {
					return errStorage
				}
				continue
			}
			keep[memberFile(m)] = true
			if rec.Registration != "" {
				keep[rec.Registration] = true
			}
		}
		active[key] = m.Epoch
	}
	for k, l := range s.live {
		if active[k] != l.epoch || configs[k.id].Generation != l.generation {
			s.revoke(k)
		}
	}
	for k, a := range s.pending {
		if configs[k.id].Generation != a.config.Generation {
			s.drop(k)
		}
	}
	entries, err := os.ReadDir(s.directory.Name())
	if err != nil {
		return errStorage
	}
	var cleanup error
	for _, entry := range entries {
		name := entry.Name()
		if keep[name] {
			continue
		}
		if prefix, _, ok := strings.Cut(name, "."); ok && keep[prefix] && strings.HasPrefix(prefix, "config-") {
			continue
		}
		if err := s.erase(name); err != nil {
			cleanup = err
		}
	}
	return cleanup
}

func (s *SignIns) readMember(m domain.ConnectionMember) (credential, error) {
	var r credential
	if s.read(memberFile(m), &r) != nil ||
		r.Member != m.MemberID ||
		r.Connection != m.ConnectionID ||
		r.Generation != m.Generation ||
		r.Epoch != m.Epoch ||
		r.Rotating ||
		!validBearer(r.Access) {
		return credential{}, errStorage
	}
	return r, nil
}

func validBearer(token string) bool { return len(token) <= 16384 && bearer.MatchString(token) }

type approved struct {
	Resource string      `json:"resource"`
	Options  OAuthConfig `json:"options"`
	Secret   string      `json:"client_secret,omitempty"`
}

func (s *SignIns) Configure(ctx context.Context, resource string, options OAuthConfig, secret string, disabled bool, save func() (domain.Connection, error)) (domain.Connection, error) {
	var c domain.Connection
	if options.ClientMode != "" {
		if !options.valid() || ValidateEndpoint(resource) != nil || len(secret) > 16384 ||
			options.AuthMethod == "none" && secret != "" ||
			!disabled && options.AuthMethod != "none" && secret == "" {
			return c, refusal("configuration", "invalid_client")
		}
	} else if secret != "" {
		return c, refusal("configuration", "invalid_client")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directory == nil {
		return c, errStorage
	}
	c, err := save()
	if err != nil {
		return c, err
	}
	if c.AuthKind == "oauth" && (!disabled || !c.Disabled || options.ClientMode != "") {
		if c.Disabled {
			secret = ""
		}
		if c.Endpoint != resource ||
			c.OAuthDigest != OAuthDigest(options) ||
			c.OAuthMode != options.ClientMode ||
			options.ClientMode == "" || c.Disabled != disabled {
			err = errBinding
		} else {
			err = s.write(configFile(c), approved{resource, options, secret})
		}
	}
	return c, errors.Join(err, s.reconcile(context.WithoutCancel(ctx)))
}

func (s *SignIns) approved(c domain.Connection) (approved, error) {
	var a approved
	if s.directory == nil ||
		s.read(configFile(c), &a) != nil ||
		a.Resource != c.Endpoint ||
		a.Options.ClientMode != c.OAuthMode ||
		OAuthDigest(a.Options) != c.OAuthDigest ||
		!a.Options.valid() {
		return approved{}, errBinding
	}
	return a, nil
}

func (s *SignIns) OAuth(_ context.Context, c domain.Connection) (OAuthConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.approved(c)
	return a.Options, err
}

func (s *SignIns) signOut(ctx context.Context, p Person, id, epoch string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directory == nil {
		return false, errStorage
	}
	_, members, err := s.store.ConnectionFiles(ctx)
	if err != nil {
		return false, errStorage
	}
	changed := false
	for _, m := range members {
		if m.MemberID == p.Member && m.ConnectionID == id {
			changed = true
			break
		}
	}
	if err := s.store.SignOutConnection(ctx, p.Member, id, epoch); err != nil {
		return false, errBinding
	}
	k := owner{p.Member, id}
	s.drop(k)
	s.revoke(k)
	return changed, s.reconcile(context.WithoutCancel(ctx))
}

func (s *SignIns) Operation(ctx context.Context, m domain.ConnectionMember) (context.Context, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(ctx, operationLimit)
	s.mu.Lock()
	_, l, err := s.current(ctx, m)
	s.mu.Unlock()
	if err != nil {
		cancel()
		return nil, nil, err
	}
	stop := context.AfterFunc(l.ctx, cancel)
	return ctx, func() { stop(); cancel() }, nil
}

func (s *SignIns) current(ctx context.Context, m domain.ConnectionMember) (domain.Connection, *lifetime, error) {
	if s.directory == nil || ctx.Err() != nil || m.Epoch == "" {
		return domain.Connection{}, nil, errBinding
	}
	c, err := s.store.GetConnection(ctx, m.MemberID, m.ConnectionID)
	if err != nil || c.Disabled || c.Generation != m.Generation || c.ID != m.ConnectionID {
		return c, nil, errBinding
	}
	got, err := s.store.GetConnectionMember(ctx, m.MemberID, c.ID, c.Generation)
	if err != nil {
		if ctx.Err() != nil {
			return c, nil, ctx.Err()
		}
		return c, nil, errStorage
	}
	if got.Epoch != m.Epoch || got.State != "active" {
		return c, nil, &AuthError{Operation: "authentication", NeedsSignIn: true}
	}
	k := owner{m.MemberID, c.ID}
	l := s.live[k]
	if l == nil || l.epoch != m.Epoch {
		s.revoke(k)
		base, cancel := context.WithCancel(context.Background())
		l = &lifetime{generation: m.Generation, epoch: m.Epoch, ctx: base, cancel: cancel}
		s.live[k] = l
	}
	return c, l, nil
}

func (s *SignIns) needsSignIn(ctx context.Context, m domain.ConnectionMember, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	latest, err := s.store.GetConnectionMember(ctx, m.MemberID, m.ConnectionID, m.Generation)
	if err != nil || latest.Epoch != m.Epoch || s.store.ConnectionNeedsSignIn(ctx, m.MemberID, latest) != nil {
		return errBinding
	}
	s.revoke(owner{m.MemberID, m.ConnectionID})
	auth := AuthError{Operation: "refresh"}
	var e *AuthError
	if errors.As(cause, &e) {
		auth = *e
	}
	auth.NeedsSignIn = true
	if s.erase(memberFile(m)) != nil {
		auth.Code = "cleanup_failed"
	}
	return &auth
}

func (s *SignIns) credential(ctx context.Context, m domain.ConnectionMember, failed string) (credential, error) {
	var empty credential
	s.mu.Lock()
	c, l, err := s.current(ctx, m)
	s.mu.Unlock()
	if err != nil || c.AuthKind == "none" {
		return empty, err
	}
	if err = l.rotation.LockContext(ctx); err != nil {
		return empty, err
	}
	defer l.rotation.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, now, currentErr := s.current(ctx, m); currentErr != nil || now != l {
		return empty, errBinding
	}
	r, err := s.readMember(m)
	if err != nil {
		return empty, s.needsSignIn(ctx, m, err)
	}
	var a approved
	if c.AuthKind == "oauth" {
		a, err = s.approved(c)
		if err != nil {
			return empty, s.needsSignIn(ctx, m, err)
		}
		r.clientSecret = a.Secret
	}
	if failed != r.Access && (r.Expiry.IsZero() || r.Expiry.After(time.Now().Add(15*time.Second))) {
		return r, nil
	}
	var reg registration
	if r.Refresh == "" ||
		!strings.HasPrefix(r.Registration, configFile(c)+".") ||
		filepath.Base(r.Registration) != r.Registration ||
		s.read(r.Registration, &reg) != nil ||
		!reg.matches(c, a.Options) {
		return empty, s.needsSignIn(ctx, m, refusal("refresh", "invalid_grant"))
	}
	// Persist the rotation intent before presenting a single-use refresh token.
	r.Rotating = true
	if err = s.write(memberFile(m), r); err != nil {
		return empty, s.needsSignIn(ctx, m, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(l.ctx, cancel)
	defer stop()
	l.refreshing = true
	s.mu.Unlock()
	updated, retryable, err := s.net.refresh(ctx, reg, r)
	s.mu.Lock()
	l.refreshing = false
	if l.ctx.Err() != nil {
		return empty, errBinding
	}
	if _, now, check := s.current(context.WithoutCancel(ctx), m); check != nil || now != l {
		return empty, errBinding
	}
	if err != nil && !retryable {
		return empty, s.needsSignIn(ctx, m, err)
	}
	if retryable {
		r.Rotating = false
		updated = r
	}
	if saveErr := s.write(memberFile(m), updated); saveErr != nil {
		return empty, s.needsSignIn(ctx, m, saveErr)
	}
	if err != nil {
		return empty, err
	}
	return updated, nil
}
