package usecase

import (
	"strings"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// ServiceTokenEnv names the environment variable that holds a project or
// organization service token (nipa_st_...). When it is set the CLI sends that token as the bearer
// for every call, never logs in, refreshes or prompts, and never stores it, so
// CI can clone and update a project headlessly. The server only accepts it on
// the read-only clone/update RPCs of the projects the token
// covers (scope contents:read).
const ServiceTokenEnv = "NIPA_SERVICE_TOKEN"

// envServiceToken returns the service token from the environment, or "".
func envServiceToken(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	return strings.TrimSpace(getenv(ServiceTokenEnv))
}

// checkServiceToken rejects a NIPA_SERVICE_TOKEN that is not a service token
// (a pasted JWT or password) before anything is sent.
func checkServiceToken(token string) error {
	if !strings.HasPrefix(token, serverDomain.ServiceTokenPrefix) {
		return domain.NewUserError(ServiceTokenEnv + " must hold a service token (" + serverDomain.ServiceTokenPrefix + "...)")
	}
	return nil
}

// serviceTokenRejected is the error a call gets when the server refused the
// service token itself; there is no session to refresh.
func serviceTokenRejected() error {
	return domain.NewTokenError("the server rejected " + ServiceTokenEnv + ": the token is unknown, revoked or expired")
}
