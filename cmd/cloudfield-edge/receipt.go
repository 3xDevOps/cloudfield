package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	edgestore "github.com/cloudfield-ai/cloudfield/internal/edge/store"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
)

const receiptsEnv = "CLOUDFIELD_EDGE_PROVISION_RECEIPTS"

const receiptUsage = `  provision-check --installation-id <id> <server id> github:<account id>
                     check whether a new order can be installed
  provision-install --installation-id <id> [--anchor <key>] <order file>
                     record a new claim and print its receipt as JSON
  provision-read --installation-id <id> <server id>
                     print the current unexpired receipt as JSON
`

var errOrderUnavailable = errors.New("order unavailable")

var receiptCommands = map[string]int{"provision-check": 2, "provision-install": 1, "provision-read": 1}

func receiptCommand(args []string, want int, getenv func(string) string, out io.Writer) error {
	verb := args[0]
	fs := flag.NewFlagSet(commandName+" servers "+verb, flag.ContinueOnError)
	dir := fs.String("data", dataDirDefault(getenv), "data directory of the edge")
	installation := fs.String("installation-id", "", "32 lowercase hexadecimal digits identifying one installation")
	var anchor string
	if verb == "provision-install" {
		fs.StringVar(&anchor, "anchor", getenv(anchorEnv), "operator root public key in unpadded base64url")
	}
	if err := parseFlags(fs, args[1:], want); err != nil {
		return err
	}
	path, err := edgeDB(*dir)
	if err != nil {
		return errOrderUnavailable
	}
	unlock, err := lockDB(*dir)
	if err != nil {
		return errOrderUnavailable
	}
	defer unlock()
	ctx := context.Background()
	id := fs.Arg(0)
	switch verb {
	case "provision-check":
		provider, subject, splitErr := splitAccount(fs.Arg(1))
		owner := edgeproto.Principal{Type: edgeproto.PrincipalAccount, Provider: provider, Subject: subject}
		if splitErr != nil || edgestore.CheckProvision(ctx, path, *installation, id, owner) != nil {
			return errOrderUnavailable
		}
		return json.NewEncoder(out).Encode(map[string]bool{"eligible_absent": true})
	case "provision-install":
		id, err = installOrder(ctx, path, *installation, anchor, fs.Arg(0))
		if err != nil {
			return errOrderUnavailable
		}
	}
	receipt, err := edgestore.ReadProvision(ctx, path, *installation, id)
	if err != nil {
		return errOrderUnavailable
	}
	return json.NewEncoder(out).Encode(receipt)
}

func installOrder(ctx context.Context, path, installation, anchor, file string) (string, error) {
	key, err := provision.ParseKey(anchor)
	if err != nil {
		return "", err
	}
	order, digest, err := provision.ReadOrder(file)
	if err != nil {
		return "", err
	}
	if order.Anchor != anchor {
		return "", errOrderUnavailable
	}
	st, err := order.Verify(key, time.Now())
	if err != nil {
		return "", err
	}
	// Key allows clock skew after expiry. Require actual certificate
	// coverage through the statement's entire remaining lifetime.
	if _, err = order.Key(key, provision.PurposeIdentity, st.NotAfter.Add(provision.ClockSkew)); err != nil {
		return "", err
	}
	s, err := edgestore.OpenCurrent(path)
	if err != nil {
		return "", err
	}
	err = s.InstallProvision(ctx, edgestore.ProvisionReceipt{
		InstallationID: installation, ServerID: st.ServerID, Owner: st.Owner, StatementID: st.StatementID,
		Digest: digest, IssuedAt: st.IssuedAt.UTC(), NotAfter: st.NotAfter.UTC(),
	})
	return st.ServerID, errors.Join(err, s.Close())
}
