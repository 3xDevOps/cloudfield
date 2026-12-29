package endpoint

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/github"
)

const (
	forwardTimeout = 10 * time.Minute
	apiTimeout     = 15 * time.Second
	apiBodyLimit   = 1 << 20
)

// errForge is a git child's failure that reached the forge; its message is
// the forge's own, redacted.
type errForge struct{ msg string }

func (e *errForge) Error() string { return e.msg }

// forgeClient reaches the forge only: no proxy from the environment, no
// redirect, and for a test only the CA and addresses it names.
func forgeClient(f Forge) (*http.Client, error) {
	transport := &http.Transport{Proxy: nil, ForceAttemptHTTP2: true, TLSHandshakeTimeout: apiTimeout}
	if f.CAFile != "" {
		pem, err := os.ReadFile(f.CAFile)
		if err != nil {
			return nil, fmt.Errorf("endpoint: read the forge CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("endpoint: %s holds no certificate", f.CAFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	if len(f.Resolve) > 0 {
		var dialer net.Dialer
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			ip, ok := f.Resolve[addr]
			if !ok {
				return nil, fmt.Errorf("endpoint: %s is not one of the forge's addresses", addr)
			}
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip, port))
		}
	}
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func basicAuth(token string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))
}

// repoURL is the forge URL of owner/name.
func (h *Handler) repoURL(fullName string) string {
	return h.cfg.Forge.GitURL + "/" + fullName + ".git"
}

// forgeEnv carries token to a git child only as configuration in its
// environment, scoped to the forge's URL.
func (h *Handler) forgeEnv(token string) []string {
	settings := []string{"credential.helper="}
	if token != "" {
		settings = append(settings, "http."+h.cfg.Forge.GitURL+"/.extraHeader=Authorization: "+basicAuth(token))
	}
	return gitengine.ConfigEnv(settings)
}

// forgeArgs are the options of a git child that talks to the forge.
func (h *Handler) forgeArgs() []string {
	args := gitengine.RemoteFlags(h.cfg.Forge.GitURL + "/")
	if h.cfg.Forge.CAFile != "" {
		args = append(args, "-c", "http.sslCAInfo="+h.cfg.Forge.CAFile)
	}
	for addr, ip := range h.cfg.Forge.Resolve {
		host, port, err := net.SplitHostPort(addr)
		if err == nil {
			args = append(args, "-c", "http.curloptResolve="+host+":"+port+":"+ip)
		}
	}
	return args
}

// forgeGit runs a git child against the forge in dir with token, every byte
// of its output redacted; env adds to its environment.
func (h *Handler) forgeGit(ctx context.Context, dir, token string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()
	argv := append(h.forgeArgs(), args...)
	if dir != "" {
		argv = append([]string{"-C", dir}, argv...)
	}
	cmd := exec.CommandContext(ctx, h.cfg.GitPath, argv...)
	cmd.Env = append(append(h.baseEnv(), env...), h.forgeEnv(token)...)
	var out bytes.Buffer
	redacted := github.NewRedactWriter(&out, github.TokenForms(token)...)
	cmd.Stdout, cmd.Stderr = redacted, redacted
	err := h.exec(cmd)
	_ = redacted.Close()
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return out.String(), fmt.Errorf("git %s: %w", args[0], err)
	}
	return out.String(), nil
}

// forgeRefs is what the forge has of a push's branch and base.
type forgeRefs struct {
	head   string // the default branch
	branch string // the tip of the pushed branch, "" when absent
	base   string // the tip of the base branch, "" when absent
}

func (h *Handler) lsRemote(ctx context.Context, fullName, token, branch, base string) (forgeRefs, error) {
	out, err := h.forgeGit(ctx, "", token, nil, "ls-remote", "--symref", h.repoURL(fullName), "HEAD", "refs/heads/"+branch, "refs/heads/"+base)
	if err != nil {
		return forgeRefs{}, unreachable(out, err)
	}
	var refs forgeRefs
	for line := range strings.Lines(out) {
		left, right, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			continue
		}
		switch {
		case right == "HEAD" && strings.HasPrefix(left, "ref: "):
			refs.head = strings.TrimPrefix(strings.TrimPrefix(left, "ref: "), "refs/heads/")
		case right == "refs/heads/"+branch:
			refs.branch = left
		case right == "refs/heads/"+base:
			refs.base = left
		}
	}
	return refs, nil
}

// fetchForge fetches the forge's base tip, and the branch's tip when it has
// one, into refs the session never sees. The objects are kept in the
// session repository, outside the push's quarantine.
func (h *Handler) fetchForge(ctx context.Context, repo, fullName, token, branch, base string, refs forgeRefs) error {
	args := []string{"fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", h.repoURL(fullName)}
	if refs.base != "" {
		args = append(args, "+refs/heads/"+base+":"+forgeBaseRef)
	}
	if refs.branch != "" {
		args = append(args, "+refs/heads/"+branch+":"+forgeBranchRef)
	}
	if len(args) == 5 {
		return nil
	}
	out, err := h.forgeGit(ctx, repo, token, nil, args...)
	if err != nil {
		return unreachable(out, err)
	}
	return nil
}

// forward pushes new to branch on the forge, leased on expected ("" for
// absent), with the push's quarantined objects visible through env.
func (h *Handler) forward(ctx context.Context, repo, fullName, token, branch, new, expected string, env []string) error {
	ref := "refs/heads/" + branch
	out, err := h.forgeGit(ctx, repo, token, env, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no",
		"--force-with-lease="+ref+":"+expected, h.repoURL(fullName), new+":"+ref)
	if err == nil {
		return nil
	}
	if msg := pushRejection(out); msg != "" {
		return &errForge{msg: msg}
	}
	return unreachable(out, err)
}

// pushRejection is the forge's reason in porcelain push output, or "" when
// the push did not get that far.
func pushRejection(out string) string {
	var remote []string
	var reason string
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "remote: "):
			if text := strings.TrimSpace(strings.TrimPrefix(line, "remote: ")); text != "" {
				remote = append(remote, text)
			}
		case strings.HasPrefix(line, "!\t"):
			fields := strings.SplitN(line, "\t", 3)
			reason = fields[len(fields)-1]
		}
	}
	if reason == "" {
		return ""
	}
	return strings.Join(append(remote, reason), "; ")
}

func unreachable(out string, err error) error {
	if text := strings.TrimSpace(out); text != "" {
		return fmt.Errorf("%w: %s", err, lastLine(text))
	}
	return err
}

func lastLine(text string) string {
	lines := strings.Split(text, "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// protected reports whether the forge applies any ruleset rule or branch
// protection to branch of fullName.
func (h *Handler) protected(ctx context.Context, fullName, token, branch string) (bool, error) {
	var rules []json.RawMessage
	found, err := h.api(ctx, token, "/repos/"+fullName+"/rules/branches/"+branchPath(branch), &rules)
	if err != nil {
		return false, err
	}
	if !found {
		return false, fmt.Errorf("GET the rules of %s: %s answered 404", branch, fullName)
	}
	if len(rules) > 0 {
		return true, nil
	}
	var b struct {
		Protected bool `json:"protected"`
	}
	found, err = h.api(ctx, token, "/repos/"+fullName+"/branches/"+branchPath(branch), &b)
	if err != nil {
		return false, err
	}
	return found && b.Protected, nil
}

// branchPath is branch as an API path: each segment escaped, the slashes
// kept.
func branchPath(branch string) string {
	segs := strings.Split(branch, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/")
}

// api GETs path from the forge's API into dst; found is false for a 404.
func (h *Handler) api(ctx context.Context, token, path string, dst any) (found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.cfg.Forge.APIURL+path, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := h.client.Do(req)
	if err != nil {
		return false, errors.New(github.Redact(err.Error(), github.TokenForms(token)...))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, apiBodyLimit))
	if err != nil {
		return false, err
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return false, nil
	case resp.StatusCode != http.StatusOK:
		return false, fmt.Errorf("GET %s: %s: %s", path, resp.Status, github.Redact(strings.TrimSpace(string(body)), github.TokenForms(token)...))
	}
	if err = json.Unmarshal(body, dst); err != nil {
		return false, fmt.Errorf("GET %s: %w", path, err)
	}
	return true, nil
}

// DefaultBranch is the forge's default branch of origin read with member's
// login; "" for an origin that is not on the forge.
func (h *Handler) DefaultBranch(ctx context.Context, member domain.MemberID, origin string) (string, error) {
	fullName, ok := carry.GitHubRepository(origin)
	if !ok {
		return "", nil
	}
	token, _, err := h.cfg.Credentials.Credentials(ctx, member)
	if err != nil {
		return "", err
	}
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}
	found, err := h.api(ctx, token, "/repos/"+fullName, &repo)
	if err != nil || !found {
		return "", err
	}
	return repo.DefaultBranch, nil
}
