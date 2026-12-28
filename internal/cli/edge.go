package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	edgeclient "github.com/3xDevOps/cloudfield/internal/edge/client"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// edgeDomain is the domain of the logical host names git remotes use for
// edge links. RFC 2606 reserves .invalid, so the name never resolves and
// never collides with a real host.
const edgeDomain = "edge.cloudfield.invalid"

const (
	// directTimeout is how long a link with an edge waits for its direct
	// address before it tries the edge.
	directTimeout = 3 * time.Second
	// tailnetTimeout bounds the whole attempt, connect and handshake, at the
	// address the server announced on its tailnet, which a computer off the
	// tailnet never reaches.
	tailnetTimeout = 2 * time.Second
)

// handshakeTimeout bounds an SSH handshake through the edge.
var handshakeTimeout = 20 * time.Second

// EdgeHost is the logical host name of serverID in git remote URLs.
func EdgeHost(serverID string) string { return serverID + "." + edgeDomain }

// ServerIDFromEdgeHost returns the server id of a logical edge host name
// in edgeDomain or in edge.cloudfield.invalid.
func ServerIDFromEdgeHost(host string) (string, bool) {
	for _, domain := range []string{edgeDomain, "edge.cloudfield.invalid"} {
		if id, ok := edgeproto.ServerIDFromHostname(host, domain); ok {
			return id, true
		}
	}
	return "", false
}

// DialLinked opens an SSH client connection to the server of cfg, a link
// with a server id. Syncd and Dial share it. The host key must derive the
// server id on every path; nothing is trusted on first use and nothing is
// written to known_hosts. The device key authenticates, as
// protocol.DeviceUser on a direct path, so a tailnet login bound to
// another member never signs it in, and as the signed-in account through
// the edge. With an address the server is dialed there first, and with an
// edge as well the edge is the fallback; when both fail the error carries
// both causes, and when only the address fails its cause goes to stderr,
// because a host key that is not the server's there means the address
// reaches another host. Without an address, the one the server announced
// on its tailnet is tried first, for tailnetTimeout, and the edge after it
// in silence.
func DialLinked(ctx context.Context, cfg Config) (*ssh.Client, error) {
	if !edgeproto.ValidServerID(cfg.ServerID) {
		return nil, fmt.Errorf("cli: %q is not a server id", cfg.ServerID)
	}
	if cfg.Addr == "" && cfg.EdgeURL == "" {
		return nil, fmt.Errorf("cli: the link to server %s has neither an address nor an edge", cfg.ServerID)
	}
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	signer, err := edgeclient.DeviceSigner(dir)
	if err != nil {
		return nil, fmt.Errorf("cli: %w", err)
	}
	var directErr error
	switch {
	case cfg.Addr != "":
		client, err := dialDirect(ctx, cfg, cfg.Addr, directTimeout, signer)
		if err == nil || cfg.EdgeURL == "" {
			return client, err
		}
		directErr = err
	case cfg.TailnetAddr != "":
		// Off the tailnet the address the server announced does not answer,
		// which is no news, so the edge follows without a word.
		tailnetCtx, cancel := context.WithTimeout(ctx, tailnetTimeout)
		client, err := dialDirect(tailnetCtx, cfg, cfg.TailnetAddr, tailnetTimeout, signer)
		cancel()
		if err == nil {
			return client, nil
		}
	}
	client, edgeErr := dialEdge(ctx, dir, cfg, signer)
	if directErr == nil {
		return client, edgeErr
	}
	if edgeErr == nil {
		// The edge admits a device that the direct path refuses until it is
		// approved, under account access; the refusal's approval demand
		// would repeat on every command and git operation.
		var (
			refused    *refusalError
			structured *edgeproto.Refused
			renewed    string
		)
		switch {
		case errors.As(directErr, &structured) && structured.Kind == edgeproto.RefusedDeviceLease:
			directErr = fmt.Errorf("%s refused this device's lease for direct connections: %w", cfg.Addr, structured)
			renewed = ", which renews the lease"
		case errors.As(directErr, &structured):
			directErr = fmt.Errorf("%s refused this device: %s", cfg.Addr, structured.Kind)
		case errors.As(directErr, &refused):
			directErr = refused.err
		}
		fmt.Fprintf(os.Stderr, "cloudfield: %v\ncloudfield: reached server %s through %s instead%s\n", directErr, cfg.ServerID, cfg.EdgeURL, renewed)
		return client, nil
	}
	return nil, fmt.Errorf("cli: server %s is unreachable\n  direct: %w\n  edge: %w", cfg.ServerID, directErr, edgeErr)
}

func dialDirect(ctx context.Context, cfg Config, addr string, timeout time.Duration, signer ssh.Signer) (*ssh.Client, error) {
	nc, err := (&net.Dialer{Timeout: timeout, Control: dialControl}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	return pinnedHandshake(ctx, nc, addr, protocol.DeviceUser, signer, pinnedHostKey(cfg.ServerID, "the linked server"))
}

// dialEdge reaches the server through the edge. The SSH user name is
// the account this device signed in as, which the server checks against
// the edge's grant. Every failure after the edge URL parsed is an
// *EdgePathError naming the layer that failed.
func dialEdge(ctx context.Context, dir string, cfg Config, signer ssh.Signer) (*ssh.Client, error) {
	edge, err := edgeclient.New(dir, cfg.EdgeURL)
	if err != nil {
		return nil, err
	}
	session, err := edge.Session()
	if err != nil {
		return nil, edgeFailure(edge, cfg.ServerID, nil, LayerAuthorization, err)
	}
	nc, err := edge.Dial(ctx, cfg.ServerID)
	if err != nil {
		fail := edgeFailure(edge, cfg.ServerID, &session, relayLayer(err), err)
		if fail.Layer == LayerRegistration {
			fail.Online = onlineServers(ctx, edge, cfg.ServerID)
		}
		return nil, fail
	}
	reportFallback(nc, edge, cfg.ServerID)
	client, err := pinnedHandshake(ctx, nc, EdgeHost(cfg.ServerID), edgeproto.AccountUser(session.Account.Account), signer,
		pinnedHostKey(cfg.ServerID, "the linked server"))
	if err != nil {
		return nil, edgeFailure(edge, cfg.ServerID, &session, handshakeLayer(err), err)
	}
	return client, nil
}

// reportFallback says on stderr why nc, which reached serverID, came
// through edge instead of the regional relay edge named, when it did.
func reportFallback(nc *edgeclient.Conn, edge *edgeclient.Client, serverID string) {
	if nc.Fallback != nil {
		fmt.Fprintf(os.Stderr, "cloudfield: %v\ncloudfield: reached server %s through %s instead\n", nc.Fallback, serverID, edge.Host())
	}
}

// DialClaim claims the server that code, a claim code as cloudfield-server
// setup printed it, names, through the edge of cfg, and returns the
// connection the server then serves as its new admin. The code travels
// only in the SSH user name, which x/crypto/ssh sends after the key
// exchange has verified the host key against the server id in the code;
// a host key that does not derive that id ends the handshake before the
// code is sent. The user name also names the account this device signed
// in as, and the server refuses a claim whose grant names another. A
// claim never uses cfg.Addr: only the edge vouches for the account a
// claim makes the owner.
func DialClaim(ctx context.Context, cfg Config, code string) (*Conn, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	edge, err := edgeclient.New(dir, cfg.EdgeURL)
	if err != nil {
		return nil, err
	}
	session, err := edge.Session()
	if err != nil {
		return nil, edgeFailure(edge, "", nil, LayerAuthorization, fmt.Errorf("cli: claim through %s: %w", edge.Host(), err))
	}
	user, serverID, err := edgeproto.ClaimUser(code, edgeproto.AccountPrincipal(session.Account.Account))
	if err != nil {
		return nil, fmt.Errorf("cli: %w", err)
	}
	cfg.ServerID = serverID
	signer, err := edgeclient.DeviceSigner(dir)
	if err != nil {
		return nil, fmt.Errorf("cli: %w", err)
	}
	nc, err := edge.DialClaim(ctx, serverID)
	if err != nil {
		return nil, edgeFailure(edge, serverID, &session, relayLayer(err), err)
	}
	start := time.Now()
	client, err := pinnedHandshake(ctx, nc, EdgeHost(serverID), user, signer, pinnedHostKey(serverID, "the server the claim code names"))
	if err != nil {
		// The handshake's own deadline, not the caller's cancellation.
		timedOut := ctx.Err() == nil && time.Since(start) >= handshakeTimeout
		return nil, edgeFailure(edge, serverID, &session, handshakeLayer(err), unconfirmedClaim(err, timedOut))
	}
	return &Conn{client: client, cfg: cfg}, nil
}

// unconfirmedClaim is err, a failed claim handshake, with what to do when
// the connection ended without the server's answer: dropped, reset,
// closed by an edge that stopped, which ends the connections it relays
// with RefusalNotConnected, or, when timedOut, past the handshake's own
// deadline, whose error the relayed connection reports in more than one
// form. The server may have spent the code by then, so the advice covers
// both a code that still works and one that is gone.
func unconfirmedClaim(err error, timedOut bool) error {
	var closed websocket.CloseError
	cutOff := timedOut || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || connReset(err) ||
		errors.As(err, &closed) && closed.Code == websocket.StatusPolicyViolation && closed.Reason == string(edgeproto.RefusalNotConnected)
	if handshakeLayer(err) == LayerAuthorization || !cutOff {
		return err
	}
	return &claimNotConfirmed{err}
}

const claimNotConfirmedAdvice = "The claim was not confirmed. Claim again with the same code; " +
	"if the claim code is refused, get a new one with sudo cloudfield-server edge claim-code."

type claimNotConfirmed struct{ err error }

func (e *claimNotConfirmed) Error() string {
	return e.err.Error() + "\n" + claimNotConfirmedAdvice
}

func (e *claimNotConfirmed) Unwrap() error { return e.err }

// DialJoin sends the join secret only in the SSH user name, after the host
// key proved the server id in the link, so neither the edge nor a server
// with another id receives it.
func DialJoin(ctx context.Context, cfg Config, link string) (*Conn, error) {
	edgeURL, serverID, invitation, secret, err := edgeproto.ParseJoinLink(link)
	if err != nil {
		return nil, fmt.Errorf("cli: %w", err)
	}
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	edge, err := edgeclient.New(dir, edgeURL)
	if err != nil {
		return nil, err
	}
	session, err := edge.Session()
	if err != nil {
		return nil, edgeFailure(edge, serverID, nil, LayerAuthorization, fmt.Errorf("cli: join through %s: %w", edge.Host(), err))
	}
	user, err := edgeproto.JoinUser(invitation, secret, edgeproto.AccountPrincipal(session.Account.Account))
	if err != nil {
		return nil, fmt.Errorf("cli: %w", err)
	}
	signer, err := edgeclient.DeviceSigner(dir)
	if err != nil {
		return nil, fmt.Errorf("cli: %w", err)
	}
	nc, err := edge.Dial(ctx, serverID)
	if err != nil {
		return nil, edgeFailure(edge, serverID, &session, relayLayer(err), err)
	}
	reportFallback(nc, edge, serverID)
	client, err := pinnedHandshake(ctx, nc, EdgeHost(serverID), user, signer, pinnedHostKey(serverID, "the server the invitation link names"))
	if err != nil {
		return nil, edgeFailure(edge, serverID, &session, handshakeLayer(err), err)
	}
	cfg.EdgeURL, cfg.ServerID = edge.URL(), serverID
	return &Conn{client: client, cfg: cfg}, nil
}

// errHostKeyRead ends a handshake once HostKeyFingerprint has the key.
var errHostKeyRead = errors.New("host key read")

// HostKeyFingerprint returns the SHA256 fingerprint of the host key
// serverID presents through the edge at edgeURL, after checking that the
// key derives serverID. It ends the connection after the key exchange,
// before this device authenticates.
func HostKeyFingerprint(ctx context.Context, edgeURL, serverID string) (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	edge, err := edgeclient.New(dir, edgeURL)
	if err != nil {
		return "", err
	}
	nc, err := edge.Dial(ctx, serverID)
	if err != nil {
		return "", edgeFailure(edge, serverID, nil, relayLayer(err), err)
	}
	defer func() { _ = nc.Close() }()
	reportFallback(nc, edge, serverID)
	pin := pinnedHostKey(serverID, "the listed server")
	var fingerprint string
	conf := &ssh.ClientConfig{
		User: "cloudfield",
		HostKeyCallback: func(host string, remote net.Addr, key ssh.PublicKey) error {
			if err := pin(host, remote, key); err != nil {
				return err
			}
			fingerprint = ssh.FingerprintSHA256(key)
			return errHostKeyRead
		},
	}
	if err := nc.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return "", fmt.Errorf("read host key of server %s: %w", serverID, err)
	}
	if _, _, _, err := handshake(ctx, nc, EdgeHost(serverID), conf); !errors.Is(err, errHostKeyRead) {
		return "", edgeFailure(edge, serverID, nil, LayerEndToEnd, fmt.Errorf("read host key of server %s: %w", serverID, err))
	}
	return fingerprint, nil
}

// pinnedHandshake runs the SSH handshake over nc, accepting only a host
// key pin accepts, and closes nc when it fails. A structured refusal in an
// authentication banner is the error itself, an *edgeproto.Refused. An
// older server's prose banner is part of the error, line by line, because
// it holds the commands that fix a refusal, such as approving a device.
func pinnedHandshake(ctx context.Context, nc net.Conn, where, user string, signer ssh.Signer, pin ssh.HostKeyCallback) (*ssh.Client, error) {
	var (
		said    []string
		refused *edgeproto.Refused
	)
	conf := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: pin,
		BannerCallback: func(message string) error {
			if r, ok := edgeproto.ParseRefusedBanner(message); ok {
				refused = r
				return nil
			}
			said = append(said, bannerLines(message)...)
			return nil
		},
	}
	if err := nc.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		_ = nc.Close()
		return nil, fmt.Errorf("ssh handshake with %s: %w", where, err)
	}
	cc, chans, reqs, err := handshake(ctx, nc, where, conf)
	if err != nil {
		_ = nc.Close()
		if refused != nil {
			return nil, refused
		}
		err = fmt.Errorf("ssh handshake with %s: %w", where, err)
		if len(said) > 0 {
			err = &refusalError{err: err, said: said}
		}
		return nil, err
	}
	if err := nc.SetDeadline(time.Time{}); err != nil {
		_ = cc.Close()
		return nil, fmt.Errorf("ssh handshake with %s: %w", where, err)
	}
	return ssh.NewClient(cc, chans, reqs), nil
}

// refusalError is a failed handshake and what the server said about it.
type refusalError struct {
	err  error
	said []string
}

func (e *refusalError) Error() string {
	return fmt.Sprintf("%v\n  server said:\n    %s", e.err, strings.Join(e.said, "\n    "))
}

func (e *refusalError) Unwrap() error { return e.err }

// bannerLines splits a banner into its non-empty lines, with control
// characters replaced so the text cannot drive the terminal it is
// printed to.
func bannerLines(message string) []string {
	var lines []string
	for line := range strings.SplitSeq(strings.ToValidUTF8(message, "?"), "\n") {
		line = strings.TrimRight(strings.Map(func(r rune) rune {
			switch {
			case r == '\t':
				return ' '
			case unicode.IsControl(r):
				return '?'
			}
			return r
		}, strings.TrimSuffix(line, "\r")), " ")
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// pinnedHostKey accepts only a host key that derives serverID; what names
// the server in the refusal.
func pinnedHostKey(serverID, what string) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if edgeproto.HostKeyMatches(key, serverID) {
			return nil
		}
		return fmt.Errorf("host key %s is server %s, not %s %s",
			ssh.FingerprintSHA256(key), edgeproto.ServerID(key), what, serverID)
	}
}
