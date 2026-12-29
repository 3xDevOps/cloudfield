package connection

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type OAuthConfig struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
	ClientMode            string   `json:"client_mode"`
	ClientID              string   `json:"client_id,omitempty"`
	AuthMethod            string   `json:"auth_method"`
	Scopes                []string `json:"scopes"`
	AnyPort               bool     `json:"any_port"`
	RequireIssuer         bool     `json:"require_issuer"`
}

var scopeWord = regexp.MustCompile(`^[\x21\x23-\x5b\x5d-\x7e]{1,256}$`)

func subset(scopes, allowed []string) bool {
	if len(scopes) > 64 {
		return false
	}
	for i, word := range scopes {
		if !scopeWord.MatchString(word) || slices.Contains(scopes[:i], word) || !slices.Contains(allowed, word) {
			return false
		}
	}
	return true
}

func (o OAuthConfig) valid() bool {
	if !subset(o.Scopes, o.Scopes) ||
		ValidateEndpoint(o.Issuer) != nil ||
		ValidateEndpoint(o.AuthorizationEndpoint) != nil ||
		ValidateEndpoint(o.TokenEndpoint) != nil ||
		o.RegistrationEndpoint != "" && ValidateEndpoint(o.RegistrationEndpoint) != nil {
		return false
	}
	if o.ClientMode == "dynamic" {
		return o.RegistrationEndpoint != "" && o.ClientID == "" && o.AuthMethod == "none"
	}
	return o.ClientMode == "registered" && o.ClientID != "" && len(o.ClientID) <= 1024 && (o.AuthMethod == "none" || o.AuthMethod == "client_secret_basic" || o.AuthMethod == "client_secret_post")
}

func (n network) oauthClient(status *int) *http.Client {
	client := n.client()
	base := client.Transport
	client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(req)
		if status != nil && resp != nil {
			*status = resp.StatusCode
		}
		if err != nil || resp.StatusCode >= 400 {
			return resp, err
		}
		data, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || !protocol.ConnectionObject(data) {
			return nil, refusal("metadata", "invalid_response")
		}
		resp.Body = io.NopCloser(bytes.NewReader(data))
		return resp, nil
	})
	return client
}

func (s *SignIns) Discover(ctx context.Context, resource string, options OAuthConfig) (OAuthConfig, error) {
	return s.net.discover(ctx, resource, options)
}

func (n network) discover(ctx context.Context, resource string, o OAuthConfig) (OAuthConfig, error) {
	ctx, cancel := context.WithTimeout(ctx, operationLimit)
	defer cancel()
	var empty OAuthConfig
	if err := ValidateEndpoint(resource); err != nil {
		return empty, err
	}
	invalid := refusal("discovery", "invalid_metadata")
	if !subset(o.Scopes, o.Scopes) {
		return empty, refusal("discovery", "invalid_scope")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", resource, nil)
	req.Header.Set("Accept", "application/json")
	resp, err := n.client().Do(req)
	if err != nil {
		return empty, refusal("discovery", "unavailable")
	}
	_ = resp.Body.Close()
	var metadata string
	if resp.StatusCode == 401 {
		challenges, parseErr := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
		if parseErr != nil {
			return empty, invalid
		}
		for _, challenge := range challenges {
			if challenge.Scheme == "bearer" && challenge.Params["resource_metadata"] != "" {
				if metadata != "" {
					return empty, invalid
				}
				metadata = challenge.Params["resource_metadata"]
			}
		}
	}
	var status int
	client := n.oauthClient(&status)
	explicit := metadata != ""
	base := "https://" + req.URL.Host + "/.well-known/oauth-protected-resource"
	if !explicit {
		metadata = base + req.URL.Path
	}
	if ValidateEndpoint(metadata) != nil {
		return empty, invalid
	}
	prm, err := oauthex.GetProtectedResourceMetadata(ctx, metadata, resource, client)
	if err != nil && status == http.StatusNotFound && !explicit && metadata != base {
		prm, err = oauthex.GetProtectedResourceMetadata(ctx, base, resource, client)
	}
	if err != nil ||
		len(prm.AuthorizationServers) == 0 ||
		len(prm.BearerMethodsSupported) > 0 && !slices.Contains(prm.BearerMethodsSupported, "header") ||
		len(prm.ScopesSupported) > 0 && !subset(o.Scopes, prm.ScopesSupported) {
		return empty, invalid
	}
	if o.Issuer == "" {
		o.Issuer = prm.AuthorizationServers[0]
	}
	if !slices.Contains(prm.AuthorizationServers, o.Issuer) || ValidateEndpoint(o.Issuer) != nil {
		return empty, invalid
	}
	asm, err := auth.GetAuthServerMetadata(ctx, o.Issuer, client)
	if err != nil ||
		asm == nil ||
		asm.Issuer != o.Issuer ||
		len(asm.GrantTypesSupported) > 0 && !slices.Contains(asm.GrantTypesSupported, "authorization_code") ||
		!slices.Contains(asm.CodeChallengeMethodsSupported, "S256") ||
		!slices.Contains(asm.ResponseTypesSupported, "code") {
		return empty, invalid
	}
	if o.AuthMethod == "" {
		o.AuthMethod = "none"
	}
	if len(asm.TokenEndpointAuthMethodsSupported) > 0 && !slices.Contains(asm.TokenEndpointAuthMethodsSupported, o.AuthMethod) ||
		len(asm.ScopesSupported) > 0 && !subset(o.Scopes, asm.ScopesSupported) {
		return empty, invalid
	}
	o.AuthorizationEndpoint = asm.AuthorizationEndpoint
	o.TokenEndpoint = asm.TokenEndpoint
	o.RegistrationEndpoint = asm.RegistrationEndpoint
	o.RequireIssuer = asm.AuthorizationResponseIssParameterSupported
	if !o.valid() {
		return empty, invalid
	}
	u, _ := url.Parse(o.AuthorizationEndpoint)
	if _, err = n.resolve(ctx, u.Hostname()); err != nil {
		return empty, err
	}
	return o, nil
}

func binding(callback string) string {
	if strings.HasPrefix(callback, "http://127.0.0.1:") {
		return "http://127.0.0.1" + protocol.ConnectionCallbackPath
	}
	return callback
}

func (r registration) matches(c domain.Connection, o OAuthConfig) bool {
	return r.Issuer == o.Issuer &&
		r.TokenEndpoint == o.TokenEndpoint &&
		r.AuthMethod == o.AuthMethod &&
		r.Resource == c.Endpoint &&
		r.ClientID != "" &&
		(o.ClientMode == "dynamic" &&
			r.ClientSecret == "" || o.ClientMode == "registered" &&
			r.ClientID == o.ClientID)
}

func regFile(c domain.Connection, callback string) string {
	return configFile(c) + "." + digest(binding(callback))
}

func (s *SignIns) registration(ctx context.Context, c domain.Connection, o OAuthConfig, callback string) (registration, error) {
	var r registration
	if err := s.registering.LockContext(ctx); err != nil {
		return r, err
	}
	defer s.registering.Unlock()
	s.mu.Lock()
	a, err := s.approved(c)
	name := regFile(c, callback)
	if err == nil && OAuthDigest(o) == c.OAuthDigest && s.read(name, &r) == nil {
		s.mu.Unlock()
		if !r.matches(c, o) || binding(r.RedirectURI) != binding(callback) {
			return registration{}, errBinding
		}
		r.RedirectURI = callback
		return r, nil
	}
	s.mu.Unlock()
	if err != nil || OAuthDigest(o) != c.OAuthDigest {
		return registration{}, errBinding
	}
	r = registration{
		Issuer:        o.Issuer,
		Resource:      c.Endpoint,
		ClientID:      o.ClientID,
		ClientSecret:  a.Secret,
		TokenEndpoint: o.TokenEndpoint,
		AuthMethod:    o.AuthMethod,
		RedirectURI:   callback,
	}
	local := binding(callback) != callback
	if o.ClientMode == "dynamic" {
		kind := "web"
		if local {
			kind = "native"
		}
		meta := &oauthex.ClientRegistrationMetadata{
			ApplicationType:         kind,
			ClientName:              "Cloudfield",
			RedirectURIs:            []string{callback},
			TokenEndpointAuthMethod: "none",
			ResponseTypes:           []string{"code"},
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			Scope:                   strings.Join(o.Scopes, " "),
		}
		resp, registrationErr := oauthex.RegisterClient(ctx, o.RegistrationEndpoint, meta, s.net.oauthClient(nil))
		if registrationErr != nil ||
			len(resp.ClientID) > 1024 ||
			resp.ClientSecret != "" ||
			resp.TokenEndpointAuthMethod != "none" ||
			!slices.Equal(resp.RedirectURIs, meta.RedirectURIs) ||
			resp.Scope != "" && !subset(strings.Fields(resp.Scope), o.Scopes) {
			if local {
				return registration{}, refusal("registration", "loopback")
			}
			return registration{}, refusal("registration", "invalid_client")
		}
		r.ClientID = resp.ClientID
	} else if local && !o.AnyPort {
		return registration{}, refusal("registration", "loopback")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err = s.approved(c); err != nil || ctx.Err() != nil {
		return registration{}, errBinding
	}
	return r, s.write(name, r)
}

func (n network) exchange(ctx context.Context, reg registration, scopes []string, form url.Values) (credential, error) {
	var empty credential
	operation := "exchange"
	if form.Get("refresh_token") != "" {
		operation = "refresh"
		form.Set("grant_type", "refresh_token")
	} else {
		form.Set("grant_type", "authorization_code")
		form.Set("redirect_uri", reg.RedirectURI)
	}
	form.Set("resource", reg.Resource)
	if reg.AuthMethod != "client_secret_basic" {
		form.Set("client_id", reg.ClientID)
	}
	if reg.AuthMethod == "client_secret_post" {
		form.Set("client_secret", reg.ClientSecret)
	}
	if ValidateEndpoint(reg.TokenEndpoint) != nil {
		return empty, errBinding
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", reg.TokenEndpoint, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var basic string
	if reg.AuthMethod == "client_secret_basic" {
		req.SetBasicAuth(url.QueryEscape(reg.ClientID), url.QueryEscape(reg.ClientSecret))
		basic = strings.TrimPrefix(req.Header.Get("Authorization"), "Basic ")
	}
	resp, err := n.oauthClient(nil).Do(req)
	if err != nil {
		return empty, refusal(operation, "unavailable")
	}
	defer func() { _ = resp.Body.Close() }()
	var result struct {
		Access  string  `json:"access_token"`
		Type    string  `json:"token_type"`
		Refresh string  `json:"refresh_token"`
		Scope   *string `json:"scope"`
		Expiry  *int64  `json:"expires_in"`
		Error   string  `json:"error"`
	}
	fail := &AuthError{Operation: operation, Code: "invalid_response", StatusCode: resp.StatusCode}
	data, err := io.ReadAll(resp.Body)
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" || !protocol.ConnectionObject(data) || json.Unmarshal(data, &result) != nil {
		return empty, fail
	}
	if resp.StatusCode != 200 || result.Error != "" {
		if result.Access != "" || result.Refresh != "" {
			return empty, fail
		}
		switch result.Error {
		case "invalid_grant", "invalid_scope", "invalid_client", "unauthorized_client", "invalid_request", "access_denied", "temporarily_unavailable":
			fail.Code = result.Error
		}
		return empty, fail
	}
	if !strings.EqualFold(result.Type, "bearer") || !validBearer(result.Access) || len(result.Refresh) > 16384 ||
		echoes([]byte(result.Access), reg.ClientSecret, basic, form.Get("code"), form.Get("code_verifier"), form.Get("refresh_token"), result.Refresh) {
		return empty, fail
	}
	if result.Scope != nil {
		actual := strings.Split(*result.Scope, " ")
		if !subset(actual, scopes) {
			fail.Code = "invalid_scope"
			return empty, fail
		}
		scopes = actual
	}
	r := credential{Access: result.Access, Refresh: result.Refresh, Scope: scopes}
	if result.Expiry != nil {
		if *result.Expiry < 1 || *result.Expiry > int64((1<<63-1)/time.Second) {
			return empty, fail
		}
		r.Expiry = time.Now().Add(time.Duration(*result.Expiry) * time.Second)
	}
	return r, nil
}

func (n network) refresh(ctx context.Context, reg registration, r credential) (credential, bool, error) {
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	result, err := n.exchange(ctx, reg, r.Scope, url.Values{"refresh_token": {r.Refresh}})
	if err != nil {
		// Reuse a single-use grant only before dispatch or on an explicit temporary refusal.
		var auth *AuthError
		retryable := !connected.Load() || errors.As(err, &auth) && auth.Code == "temporarily_unavailable"
		return credential{}, retryable, err
	}
	if result.Refresh != "" {
		r.Refresh = result.Refresh
	}
	r.Scope, r.Access, r.Expiry, r.Rotating = result.Scope, result.Access, result.Expiry, false
	return r, false, nil
}

type attempt struct {
	person          Person
	config          domain.Connection
	epoch           string
	handle          [32]byte
	state, verifier string
	reg             registration
	options         OAuthConfig
	result          protocol.ConnectionReturn
	expires         time.Time
	timer           *time.Timer
	ctx             context.Context
	cancel          context.CancelFunc
	consumed        bool
}

func randomValue() string {
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

func (s *SignIns) begin(ctx context.Context, p Person, id string, g int64, epoch, kind string) (*attempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directory == nil {
		return nil, errStorage
	}
	c, err := s.store.GetConnection(ctx, p.Member, id)
	if err != nil ||
		c.ID != id ||
		c.Generation != g ||
		c.Disabled ||
		c.AuthKind != kind ||
		c.Transport != "http" && (kind != "none" ||
			c.Transport != "stdio") {
		return nil, errBinding
	}
	m, err := s.store.GetConnectionMember(ctx, p.Member, id, g)
	if err != nil || m.Epoch != epoch {
		return nil, errBinding
	}
	k := owner{p.Member, id}
	s.drop(k)
	base, cancel := context.WithCancel(context.Background())
	a := &attempt{person: p, config: c, epoch: epoch, expires: time.Now().Add(10 * time.Minute), ctx: base, cancel: cancel}
	s.pending[k] = a
	a.timer = time.AfterFunc(time.Until(a.expires), func() { s.end(a) })
	return a, nil
}

func (s *SignIns) end(a *attempt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := owner{a.person.Member, a.config.ID}
	if s.pending[k] == a {
		s.drop(k)
	}
}

func (a *attempt) operation(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(ctx, operationLimit)
	stop := context.AfterFunc(a.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}

func (s *SignIns) start(ctx context.Context, p Person, params protocol.ConnectionSignInParams, check func(context.Context) error) (protocol.ConnectionSignInResult, error) {
	var empty protocol.ConnectionSignInResult
	c, err := s.store.GetConnection(ctx, p.Member, params.ConnectionID)
	if err != nil {
		return empty, errBinding
	}
	if c.AuthKind == "none" && params.Port == 0 {
		m, connectErr := s.connect(ctx, p, params.ConnectionID, params.Generation, params.Epoch, "none", "", check)
		return status(m, "none"), connectErr
	}
	callback := p.Origin + protocol.ConnectionCallbackPath
	if p.Device != "" {
		if params.Port < 1 || params.Port > 65535 {
			return empty, refusal("sign-in", "loopback")
		}
		callback = "http://127.0.0.1:" + strconv.Itoa(params.Port) + protocol.ConnectionCallbackPath
	} else if p.Tab == "" || params.Port != 0 || !strings.HasPrefix(p.Origin, "https://") {
		return empty, errBinding
	}
	a, err := s.begin(ctx, p, params.ConnectionID, params.Generation, params.Epoch, "oauth")
	if err != nil {
		return empty, err
	}
	keep := false
	defer func() {
		if !keep {
			s.end(a)
		}
	}()
	ctx, cancel := a.operation(ctx)
	defer cancel()
	o, err := s.OAuth(ctx, a.config)
	if err != nil {
		return empty, err
	}
	if p.Device != "" && o.ClientMode == "registered" && !o.AnyPort {
		return empty, refusal("sign-in", "loopback")
	}
	current, err := s.net.discover(ctx, a.config.Endpoint, o)
	if err != nil {
		return empty, err
	}
	if OAuthDigest(current) != a.config.OAuthDigest {
		return empty, errBinding
	}
	if err = check(ctx); err != nil {
		return empty, err
	}
	reg, err := s.registration(ctx, a.config, o, callback)
	if err != nil {
		return empty, err
	}
	handle := randomValue()
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.ctx.Err() != nil || ctx.Err() != nil {
		return empty, errExpired
	}
	a.handle = sha256.Sum256([]byte(handle))
	a.state = randomValue()
	a.verifier = oauth2.GenerateVerifier()
	a.reg = reg
	a.options = o
	cfg := oauth2.Config{ClientID: reg.ClientID, RedirectURL: callback, Endpoint: oauth2.Endpoint{AuthURL: o.AuthorizationEndpoint}, Scopes: o.Scopes}
	authURL := cfg.AuthCodeURL(a.state, oauth2.S256ChallengeOption(a.verifier), oauth2.SetAuthURLParam("resource", reg.Resource))
	keep = true
	return protocol.ConnectionSignInResult{AuditTarget: a.config.ID, Mode: "oauth", Handle: handle, State: a.state, AuthorizationURL: authURL, ExpiresAt: a.expires.UTC().Format(time.RFC3339)}, nil
}

func (a *attempt) matches(r protocol.ConnectionReturn) bool {
	return r.Valid() && r.State == a.state && (r.Issuer == a.reg.Issuer || !a.options.RequireIssuer && r.Issuer == "")
}

func (s *SignIns) Return(browser Person, r protocol.ConnectionReturn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if browser.Device != "" || browser.Tab != "" || browser.Origin == "" {
		return false
	}
	for _, a := range s.pending {
		p := a.person
		p.Tab = ""
		if p == browser && !a.consumed && a.result.State == "" && time.Now().Before(a.expires) && a.state != "" && a.state == r.State {
			if !a.matches(r) {
				a.result = protocol.ConnectionReturn{State: r.State, Error: "invalid_response"}
				return false
			}
			a.result = r
			return true
		}
	}
	return false
}

func (s *SignIns) take(p Person, params protocol.ConnectionSignInParams, cancel bool, target *string) (*attempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := sha256.Sum256([]byte(params.Handle))
	for k, a := range s.pending {
		if a.person != p || a.handle != hash || params.Handle == "" {
			continue
		}
		*target = a.config.ID
		if cancel {
			s.drop(k)
			return nil, nil
		}
		if a.consumed || !time.Now().Before(a.expires) {
			return nil, errExpired
		}
		if p.Device != "" {
			if !a.matches(params.ConnectionReturn) {
				return nil, refusal("sign-in", "invalid_response")
			}
			a.result = params.ConnectionReturn
		} else if params.ConnectionReturn != (protocol.ConnectionReturn{}) {
			return nil, errBinding
		}
		if a.result.State == "" {
			return nil, nil
		}
		a.consumed = true
		if a.result.Error != "" {
			s.drop(k)
			if a.result.Error == "invalid_response" {
				return nil, refusal("sign-in", "invalid_response")
			}
			return nil, refusal("sign-in", "access_denied")
		}
		return a, nil
	}
	return nil, errExpired
}

func (s *SignIns) verify(ctx context.Context, a *attempt, check func(context.Context) error) error {
	if a.ctx.Err() != nil || ctx.Err() != nil || !time.Now().Before(a.expires) {
		return errExpired
	}
	if err := check(ctx); err != nil {
		return err
	}
	c := a.config
	current, err := s.store.GetConnection(ctx, a.person.Member, c.ID)
	if err != nil || current.Disabled || current.Generation != c.Generation || current.ConnectionConfig != c.ConnectionConfig {
		return errBinding
	}
	member, err := s.store.GetConnectionMember(ctx, a.person.Member, c.ID, c.Generation)
	if err != nil || member.Epoch != a.epoch {
		return errBinding
	}
	return nil
}

func (s *SignIns) finish(ctx context.Context, p Person, params protocol.ConnectionSignInParams, check func(context.Context) error) (protocol.ConnectionSignInResult, error) {
	var result protocol.ConnectionSignInResult
	a, err := s.take(p, params, false, &result.AuditTarget)
	if err != nil {
		return result, err
	}
	if a == nil {
		result.Pending = true
		return result, nil
	}
	defer s.end(a)
	ctx, cancel := a.operation(ctx)
	defer cancel()
	if err = s.verify(ctx, a, check); err != nil {
		return result, err
	}
	r, err := s.net.exchange(ctx, a.reg, a.options.Scopes, url.Values{"code": {a.result.Code}, "code_verifier": {a.verifier}})
	if err != nil {
		return result, err
	}
	r.Registration = regFile(a.config, a.reg.RedirectURI)
	m, err := s.activate(ctx, a, r, check)
	if err != nil {
		return result, err
	}
	return status(m, "oauth"), nil
}

func status(m domain.ConnectionMember, mode string) protocol.ConnectionSignInResult {
	return protocol.ConnectionSignInResult{AuditTarget: m.ConnectionID, Mode: mode, Status: m.State, Epoch: m.Epoch}
}

func (s *SignIns) Handle(ctx context.Context, p Person, method string, params protocol.ConnectionSignInParams, check func(context.Context) error) (protocol.ConnectionSignInResult, error) {
	var empty protocol.ConnectionSignInResult
	if len(params.ConnectionID) > 256 || len(params.Epoch) > 256 || len(params.Handle) > 128 {
		return empty, errBinding
	}
	switch method {
	case protocol.MethodConnectionSignInStart:
		return s.start(ctx, p, params, check)
	case protocol.MethodConnectionSignInToken:
		m, err := s.Token(ctx, p, params.ConnectionID, params.Generation, params.Epoch, params.Token, check)
		return status(m, "bearer"), err
	case protocol.MethodConnectionSignInFinish:
		return s.finish(ctx, p, params, check)
	case protocol.MethodConnectionSignInCancel:
		_, err := s.take(p, params, true, &empty.AuditTarget)
		return empty, err
	case protocol.MethodConnectionSignOut:
		changed, err := s.signOut(ctx, p, params.ConnectionID, params.Epoch)
		return protocol.ConnectionSignInResult{Status: "signed_out", Changed: changed}, err
	}
	return empty, errBinding
}

func (s *SignIns) Token(ctx context.Context, p Person, id string, g int64, epoch, token string, check func(context.Context) error) (domain.ConnectionMember, error) {
	if !validBearer(token) {
		return domain.ConnectionMember{}, refusal("token", "invalid_token")
	}
	return s.connect(ctx, p, id, g, epoch, "bearer", token, check)
}

func (s *SignIns) connect(ctx context.Context, p Person, id string, g int64, epoch, kind, token string, check func(context.Context) error) (domain.ConnectionMember, error) {
	a, err := s.begin(ctx, p, id, g, epoch, kind)
	if err != nil {
		return domain.ConnectionMember{}, err
	}
	defer s.end(a)
	ctx, cancel := a.operation(ctx)
	defer cancel()
	return s.activate(ctx, a, credential{Access: token}, check)
}

func (s *SignIns) activate(ctx context.Context, a *attempt, r credential, check func(context.Context) error) (domain.ConnectionMember, error) {
	var empty domain.ConnectionMember
	c := a.config
	member := a.person.Member
	verify := func(ctx context.Context) error { return s.verify(ctx, a, check) }
	if err := verify(ctx); err != nil {
		return empty, err
	}
	var tr mcp.Transport
	if c.Transport == "http" {
		if err := ValidateEndpoint(c.Endpoint); err != nil {
			return empty, err
		}
		tr = s.probeTransport(ctx, c.Endpoint, r, verify, a)
	}
	var tools []Tool
	var err error
	if s.probe != nil {
		tools, err = s.probe(ctx, member, c, verify, tr)
	} else if tr != nil {
		var session *Session
		session, err = Open(ctx, tr)
		if err == nil {
			tools, err = session.List(ctx)
			err = errors.Join(err, session.Close())
		}
	} else {
		return empty, errBinding
	}
	if err != nil {
		var auth *AuthError
		if errors.As(err, &auth) {
			return empty, auth
		}
		var local *StdioError
		if errors.As(err, &local) {
			return empty, local
		}
		var report *Error
		if errors.As(err, &report) {
			return empty, &AuthError{Operation: "list", StatusCode: report.StatusCode}
		}
		return empty, refusal("list", "unavailable")
	}
	pins := make([]domain.ConnectionTool, 0, len(tools))
	for _, t := range tools {
		pins = append(pins, domain.ConnectionTool{Name: t.Name, Pin: t.Pin})
	}
	if err = verify(ctx); err != nil {
		return empty, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := owner{member, c.ID}
	if s.pending[k] != a || !time.Now().Before(a.expires) || ctx.Err() != nil {
		return empty, errExpired
	}
	r.Member, r.Connection, r.Generation, r.Epoch = member, c.ID, c.Generation, randomValue()
	name := memberFile(domain.ConnectionMember{MemberID: member, ConnectionID: c.ID, Generation: c.Generation, Epoch: r.Epoch})
	if c.AuthKind != "none" {
		if err = s.write(name, r); err != nil {
			return empty, err
		}
	}
	if err = check(ctx); err != nil {
		return empty, errors.Join(err, s.erase(name))
	}
	if !time.Now().Before(a.expires) || ctx.Err() != nil {
		return empty, errors.Join(errExpired, s.erase(name))
	}
	m, err := s.store.SignInConnection(ctx, member, c.ID, c.Generation, a.epoch, r.Epoch, pins...)
	if err != nil {
		return empty, errors.Join(errBinding, s.erase(name))
	}
	s.revoke(k)
	if a.epoch != "" {
		old := m
		old.Epoch = a.epoch
		if err = s.erase(memberFile(old)); err != nil {
			slog.WarnContext(ctx, "Connection credential cleanup pending reconciliation", "error", err)
		}
	}
	return m, nil
}
