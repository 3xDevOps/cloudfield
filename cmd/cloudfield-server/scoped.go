package main

import (
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/repotoken"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// repositoryTokens checks the flags of -scoped-sessions against each other
// and returns the token broker's client, nil when none is configured.
func repositoryTokens(o *serveOptions) (scheduler.RepositoryTokens, error) {
	if *o.scopedSessions && *o.vmUnloadAfter <= 0 {
		return nil, errors.New("serve: -scoped-sessions needs -vm-unload-after above 0: a scoped session's VM is paused in memory, then stopped, and never saved to disk")
	}
	files := []string{*o.tokenBrokerCA, *o.tokenBrokerCert, *o.tokenBrokerKey, *o.tokenTeamCert, *o.tokenKeyCert}
	if *o.tokenBroker == "" {
		for _, file := range files {
			if file != "" {
				return nil, errors.New("serve: the -repository-token flags need -repository-token-broker")
			}
		}
		return nil, nil
	}
	if !*o.scopedSessions {
		return nil, errors.New("serve: -repository-token-broker needs -scoped-sessions: only a scoped session takes its GitHub token from a broker")
	}
	for _, file := range files {
		if file == "" {
			return nil, errors.New("serve: -repository-token-broker needs -repository-token-ca, -repository-token-cert, -repository-token-key, -repository-token-team-certificate and -repository-token-key-certificate")
		}
	}
	client, err := repotoken.NewTLS(*o.tokenBroker, files[0], files[1], files[2], files[3], files[4])
	if err != nil {
		return nil, err
	}
	return client, nil
}
