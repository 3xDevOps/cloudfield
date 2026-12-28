package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/cli"
	edgeclient "github.com/3xDevOps/cloudfield/internal/edge/client"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

func init() {
	register(command{
		name:    "login",
		short:   "sign in with GitHub to reach your servers through the edge",
		usage:   "cloudfield login [--edge <url>] [--label <name>] [--json]",
		example: "cloudfield login --json",
		flags:   true,
		run:     runLogin,
	})
}

const edgeFlagUsage = "edge URL (default: the one edge you are signed in to, else the project's edge at the address you are signed in to or linked through, else " +
	edgeclient.DefaultURL + ")"

// edgeClient is the client for the --edge flag's value, or the edge
// edgeclient.Choose picks without one.
func edgeClient(edgeURL string) (*edgeclient.Client, error) {
	dir, err := cli.Dir()
	if err != nil {
		return nil, err
	}
	var linked []string
	if edgeURL == "" {
		if linked, err = cli.LinkedEdges(); err != nil {
			return nil, err
		}
	}
	return edgeclient.Choose(dir, edgeURL, linked)
}

func runLogin(args []string) error {
	fs := newFlagSet("login")
	edgeURL := fs.String("edge", "", edgeFlagUsage)
	label := fs.String("label", "", "name of this device on the edge's Devices page (default: this machine's host name)")
	jsonOut := fs.Bool("json", false, "print the sign-in address and code as one JSON line, then the result as another; opens no browser")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(named("usage: cloudfield login [--edge <url>] [--label <name>] [--json]"))
	}
	client, err := edgeClient(*edgeURL)
	if err != nil {
		return err
	}
	if *label == "" {
		if *label, err = os.Hostname(); err != nil {
			return fmt.Errorf("login: name this device with --label: %w", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	login, err := client.StartLogin(ctx, *label)
	if err != nil {
		return err
	}
	if *jsonOut {
		return loginAgain(loginJSON(ctx, os.Stdout, client, login))
	}
	c := attribution.ColorsFor(os.Stdout)
	fmt.Printf("Sign in with GitHub: open %s and enter the code %s\n", c.Cmd(login.VerificationURI), c.Cmd(login.UserCode))
	openBrowser(login.VerificationURI)
	fmt.Println("Waiting for you to confirm the code...")
	session, err := client.Wait(ctx, login)
	if err != nil {
		return loginAgain(err)
	}
	name := cli.SelfCommand()
	fmt.Printf("%s as %s on %s. This device is %q.\n", c.Done("Signed in"), accountName(session.Account.Account), client.Host(), session.Device.Label)
	fmt.Println(c.Dim("It stays signed in until " + name + " logout."))
	if _, err := cli.Load(); errors.Is(err, cli.ErrNotLinked) {
		fmt.Printf("Next: %s lists the servers you can open or join; %s claims one you set up\n", c.Cmd(name+" servers"), c.Cmd(name+" link --claim <code>"))
	}
	return nil
}

// loginAgain says what to run after a sign-in that did not finish. The
// edge client's error names no command: the dashboard shows it too.
func loginAgain(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("%w; run %s login again", err, cli.SelfCommand())
}

// loginLine's fields are those of the gateway's edge.login answer, plus
// ExpiresAt and Device.
type loginLine struct {
	State           string                 `json:"state"`
	Edge            string                 `json:"edge"`
	SigninOrigin    string                 `json:"signin_origin"`
	UserCode        string                 `json:"user_code"`
	VerificationURI string                 `json:"verification_uri"`
	ExpiresAt       string                 `json:"expires_at"`
	Account         *edgeproto.AccountInfo `json:"account,omitempty"`
	Device          *edgeproto.Device      `json:"device,omitempty"`
	Error           string                 `json:"error,omitempty"`
}

func loginJSON(ctx context.Context, w io.Writer, client *edgeclient.Client, login *edgeclient.Login) error {
	line := loginLine{
		State: "pending", Edge: client.URL(), SigninOrigin: login.SigninOrigin, UserCode: login.UserCode,
		VerificationURI: login.VerificationURI, ExpiresAt: login.Expires.UTC().Format(time.RFC3339),
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(line); err != nil {
		return err
	}
	session, waitErr := client.Wait(ctx, login)
	if waitErr != nil {
		line.State, line.Error = "failed", waitErr.Error()
	} else {
		line.State, line.Account, line.Device = "signed_in", &session.Account, &session.Device
	}
	if err := enc.Encode(line); err != nil {
		return err
	}
	return waitErr
}

// accountName is how a person recognizes their own account.
func accountName(a edgeproto.Account) string {
	switch {
	case a.Login != "":
		return a.Login + " (" + a.Provider + ")"
	case a.Email != "":
		return a.Email + " (" + a.Provider + ")"
	default:
		return a.Provider + " user " + a.Subject
	}
}
