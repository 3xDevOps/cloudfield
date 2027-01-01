package templates

import (
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// ProviderOther takes any tool's request.
const ProviderOther = "other"

// provider is one tool whose web requests launch templates. Everything
// past it treats every tool the same.
type provider struct {
	label string
	// signature checks the tool's own signature of body, made with a
	// secret the tool generates. A tool without one sends the key the
	// server generates instead.
	signature func(h http.Header, body []byte, secret string) bool
	read      func(h http.Header, m object) alert
}

var providers = map[string]provider{
	"sentry":      {label: "Sentry", signature: sentrySigned, read: readSentry},
	"datadog":     {label: "Datadog", read: readAny},
	"pagerduty":   {label: "PagerDuty", signature: pagerDutySigned, read: readPagerDuty},
	"grafana":     {label: "Grafana", read: readGrafana},
	ProviderOther: {label: "Another tool", read: readAny},
}

type alertStatus int

const (
	firing alertStatus = iota
	resolved
	// quiet is a request that reports no problem, such as a tool's ping.
	quiet
)

// alert is what a request says, in the words every tool shares.
type alert struct {
	// group is the same for every request about one problem; empty when
	// the tool names none.
	group  string
	title  string
	link   string
	status alertStatus
}

// readAlert never fails: a tool that changes its format still launches the
// template, with the request as it came.
func (p provider) readAlert(h http.Header, body []byte) alert {
	var m object
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	_ = d.Decode(&m)
	a := p.read(h, m)
	a.title = cmp.Or(oneLine(a.title, 200), p.label+" request")
	if u, err := url.Parse(a.link); err != nil || u.Scheme != "https" && u.Scheme != "http" || len(a.link) > 2048 {
		a.link = ""
	}
	if len(a.group) > 256 {
		sum := sha256.Sum256([]byte(a.group))
		a.group = hex.EncodeToString(sum[:])
	}
	return a
}

// readSentry reads an integration's webhooks: an alert rule's action, a
// metric alert and, when subscribed to, issues and errors.
func readSentry(h http.Header, m object) alert {
	action := m.text("action")
	switch h.Get("Sentry-Hook-Resource") {
	case "event_alert", "error":
		e := cmp.Or(m.text("data", "event", "issue_id"), m.text("data", "error", "issue_id"))
		return alert{
			group: prefixed("issue:", e),
			title: cmp.Or(m.text("data", "event", "title"), m.text("data", "error", "title")),
			link:  cmp.Or(m.text("data", "event", "web_url"), m.text("data", "error", "web_url")),
		}
	case "issue":
		a := alert{
			group: prefixed("issue:", m.text("data", "issue", "id")),
			title: m.text("data", "issue", "title"), link: m.text("data", "issue", "web_url"), status: quiet,
		}
		switch action {
		case "created", "unresolved":
			a.status = firing
		case "resolved":
			a.status = resolved
		}
		return a
	case "metric_alert":
		return alert{
			group: prefixed("metric:", m.text("data", "metric_alert", "id")),
			title: m.text("data", "description_title"), link: m.text("data", "web_url"), status: statusOf(action),
		}
	}
	return alert{status: quiet}
}

func readPagerDuty(_ http.Header, m object) alert {
	a := alert{
		group: m.text("event", "data", "id"), title: m.text("event", "data", "title"),
		link: m.text("event", "data", "html_url"), status: quiet,
	}
	switch m.text("event", "event_type") {
	case "incident.triggered", "incident.reopened":
		a.status = firing
	case "incident.resolved":
		a.status = resolved
	}
	return a
}

func readGrafana(_ http.Header, m object) alert {
	a := alert{group: m.text("groupKey"), title: m.text("title"), link: m.text("externalURL"), status: statusOf(m.text("status"))}
	if alerts, _ := m["alerts"].([]any); len(alerts) > 0 {
		if first, ok := alerts[0].(map[string]any); ok {
			a.link = cmp.Or(object(first).text("generatorURL"), a.link)
		}
	}
	return a
}

// readAny reads the fields docs/web-requests.md names, all optional.
func readAny(_ http.Header, m object) alert {
	return alert{
		group: m.text("group"), title: m.text("title"),
		link: cmp.Or(m.text("link"), m.text("url")), status: statusOf(m.text("status")),
	}
}

func statusOf(s string) alertStatus {
	if slices.Contains([]string{"resolved", "recovered", "ok", "closed"}, strings.ToLower(s)) {
		return resolved
	}
	return firing
}

func sentrySigned(h http.Header, body []byte, secret string) bool {
	return signedWith(h.Get("Sentry-Hook-Signature"), body, secret)
}

// pagerDutySigned takes any of the header's signatures: PagerDuty sends
// one per secret while a secret is being replaced.
func pagerDutySigned(h http.Header, body []byte, secret string) bool {
	return slices.ContainsFunc(strings.Split(h.Get("X-PagerDuty-Signature"), ","), func(s string) bool {
		v1, ok := strings.CutPrefix(strings.TrimSpace(s), "v1=")
		return ok && signedWith(v1, body, secret)
	})
}

func signedWith(signature string, body []byte, secret string) bool {
	got, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// keySent reports whether the request carries key as a bearer token, or as
// the password a tool sends for https://any:key@host addresses.
func keySent(r *http.Request, key string) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		_, got, _ = r.BasicAuth()
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(key)) == 1
}

// object is a decoded JSON object; text reads the string or number at a
// path of keys, "" where there is none.
type object map[string]any

func (o object) text(path ...string) string {
	var v any = map[string]any(o)
	for _, key := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return ""
		}
		v = m[key]
	}
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}

func prefixed(prefix, s string) string {
	if s == "" {
		return ""
	}
	return prefix + s
}

// oneLine is s with its control characters as spaces, cut to n runes.
func oneLine(s string, n int) string {
	r := []rune(strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)))
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return string(r)
}
