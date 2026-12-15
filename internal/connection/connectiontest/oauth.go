package connectiontest

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"golang.org/x/oauth2"
)

// OAuth uses synthetic accounts. Configure BaseURL, Resource and Account
// before serving requests. Use Authorize as the tracker's Account function.
type OAuth struct {
	counts
	BaseURL, Resource, Account string

	mu      sync.Mutex
	clients map[string][]string
	codes   map[string]grant
	refresh map[string]grant
	access  map[string]string
}

type grant struct {
	account, client, redirect, challenge, resource string
}

func NewOAuth() *OAuth {
	return &OAuth{clients: map[string][]string{}, codes: map[string]grant{}, refresh: map[string]grant{}, access: map[string]string{}}
}

func (a *OAuth) Authorize(r *http.Request) string {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.access[token]
}

func (a *OAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	fail := func(reason string) {
		w.WriteHeader(http.StatusBadRequest)
		_ = enc.Encode(map[string]string{"error": reason})
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	resource, _ := url.Parse(a.Resource)
	const protected = "/.well-known/oauth-protected-resource"
	switch r.Method + " " + r.URL.Path {
	case "GET " + protected, "GET " + protected + resource.Path:
		_ = enc.Encode(map[string]any{"resource": a.Resource, "authorization_servers": []string{a.BaseURL}, "bearer_methods_supported": []string{"header"}})
	case "GET /.well-known/oauth-authorization-server":
		_ = enc.Encode(map[string]any{
			"issuer": a.BaseURL, "authorization_endpoint": a.BaseURL + "/authorize",
			"registration_endpoint": a.BaseURL + "/register", "token_endpoint": a.BaseURL + "/token",
			"code_challenge_methods_supported":               []string{"S256"},
			"response_types_supported":                       []string{"code"},
			"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported":          []string{"none"},
			"authorization_response_iss_parameter_supported": true,
		})
	case "POST /register":
		var client struct {
			Redirects []string `json:"redirect_uris"`
		}
		if json.NewDecoder(r.Body).Decode(&client) != nil || len(client.Redirects) == 0 {
			fail("invalid_redirect_uri")
			return
		}
		id := rand.Text()
		a.clients[id] = client.Redirects
		a.record("", "register")
		w.WriteHeader(http.StatusCreated)
		_ = enc.Encode(map[string]any{"client_id": id, "redirect_uris": client.Redirects, "token_endpoint_auth_method": "none"})
	case "GET /authorize":
		q := r.URL.Query()
		account := q.Get("login_hint")
		if account == "" {
			account = a.Account
		}
		g := grant{account, q.Get("client_id"), q.Get("redirect_uri"), q.Get("code_challenge"), q.Get("resource")}
		callback, err := url.Parse(g.redirect)
		if err != nil || !callback.IsAbs() || !slices.Contains(a.clients[g.client], g.redirect) ||
			q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || g.challenge == "" ||
			g.account == "" || g.resource == "" || g.resource != a.Resource {
			fail("invalid_request")
			return
		}
		code := rand.Text()
		a.codes[code] = g
		a.record(g.account, "authorize")
		params := callback.Query()
		params.Set("code", code)
		params.Set("state", q.Get("state"))
		params.Set("iss", a.BaseURL)
		callback.RawQuery = params.Encode()
		w.Header().Set("Location", callback.String())
		w.WriteHeader(http.StatusFound)
	case "POST /token":
		if r.ParseForm() != nil {
			fail("invalid_request")
			return
		}
		form := r.PostForm
		kind := form.Get("grant_type")
		source, key := a.codes, form.Get("code")
		switch kind {
		case "refresh_token":
			source, key = a.refresh, form.Get("refresh_token")
		case "authorization_code":
			g := source[key]
			verifier := form.Get("code_verifier")
			if g.redirect != form.Get("redirect_uri") || verifier == "" || oauth2.S256ChallengeFromVerifier(verifier) != g.challenge {
				fail("invalid_grant")
				return
			}
		default:
			fail("unsupported_grant_type")
			return
		}
		g, ok := source[key]
		if !ok || g.client != form.Get("client_id") || g.resource != form.Get("resource") || g.resource != a.Resource {
			fail("invalid_grant")
			return
		}
		delete(source, key)
		access, refresh := rand.Text(), rand.Text()
		a.access[access], a.refresh[refresh] = g.account, g
		a.record(g.account, kind)
		_ = enc.Encode(map[string]any{"token_type": "Bearer", "access_token": access, "refresh_token": refresh, "expires_in": 3600})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}
