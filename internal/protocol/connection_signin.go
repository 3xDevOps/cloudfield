package protocol

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	MethodConnectionSignInStart  = "connection.signin.start"
	MethodConnectionSignInFinish = "connection.signin.finish"
	MethodConnectionSignInCancel = "connection.signin.cancel"
	MethodConnectionSignInToken  = "connection.signin.token"
	MethodConnectionSignOut      = "connection.signout"
	ConnectionCallbackPath       = "/connection/callback"
)

type ConnectionSignInParams struct {
	ConnectionID string `json:"connection_id,omitempty"`
	Generation   int64  `json:"generation,omitempty"`
	Epoch        string `json:"epoch,omitempty"`
	Port         int    `json:"port,omitempty"`
	Token        string `json:"token,omitempty"`
	Handle       string `json:"handle,omitempty"`
	Tab          string `json:"tab,omitempty"`
	GatewayLink  string `json:"gateway_link,omitempty"`
	ConnectionReturn
}

type ConnectionReturn struct {
	State  string `json:"state,omitempty"`
	Code   string `json:"code,omitempty"`
	Issuer string `json:"iss,omitempty"`
	Error  string `json:"error,omitempty"`
}

type ConnectionSignInResult struct {
	AuditTarget      string `json:"-"`
	Changed          bool   `json:"changed,omitempty"`
	Mode             string `json:"mode,omitempty"`
	AuthorizationURL string `json:"authorization_url,omitempty"`
	State            string `json:"state,omitempty"`
	Handle           string `json:"handle,omitempty"`
	ExpiresAt        string `json:"expires_at,omitempty"`
	Pending          bool   `json:"pending,omitempty"`
	Status           string `json:"status,omitempty"`
	Epoch            string `json:"epoch,omitempty"`
}

func ConnectionObject(data []byte) bool {
	if !utf8.Valid(data) || !json.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, _ := d.Token(); tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		k, _ := d.Token()
		name := strings.ToLower(k.(string))
		var raw json.RawMessage
		if seen[name] || d.Decode(&raw) != nil || string(raw) == "null" {
			return false
		}
		seen[name] = true
	}
	return true
}

func DecodeConnectionParams(data []byte, v any) error {
	invalid := errors.New("invalid connection parameters")
	if len(data) > 32<<10 || !ConnectionObject(data) {
		return invalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		return invalid
	}
	return nil
}

func (r ConnectionReturn) Valid() bool {
	if len(r.State) != 43 || len(r.Code) > 4096 || len(r.Issuer) > 2048 || len(r.Error) > 128 || (r.Code == "") == (r.Error == "") {
		return false
	}
	for _, field := range []string{r.State, r.Code, r.Issuer, r.Error} {
		for _, c := range field {
			if c < 0x21 || c > 0x7e {
				return false
			}
		}
	}
	return true
}

func ConnectionCallback(r *http.Request) (ConnectionReturn, bool) {
	if r.Method != "GET" || r.URL.EscapedPath() != ConnectionCallbackPath || len(r.URL.RawQuery) > 8192 {
		return ConnectionReturn{}, false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return ConnectionReturn{}, false
	}
	for _, v := range q {
		if len(v) != 1 || v[0] == "" {
			return ConnectionReturn{}, false
		}
	}
	result := ConnectionReturn{State: q.Get("state"), Code: q.Get("code"), Issuer: q.Get("iss"), Error: q.Get("error")}
	if !result.Valid() {
		return ConnectionReturn{}, false
	}
	if result.Error != "" && result.Error != "access_denied" {
		result.Error = "authorization_failed"
	}
	return result, true
}

func WriteConnectionReturn(w http.ResponseWriter, accepted bool) {
	const script = `history.replaceState(null,"",location.pathname)`
	sum := sha256.Sum256([]byte(script))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; script-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	if !accepted {
		w.WriteHeader(http.StatusBadRequest)
	}
	_, _ = io.WriteString(w, `<!doctype html><title>Cloudfield</title><script>`+script+`</script>Return to the Cloudfield tab where you started sign-in.`)
}
