package usecase

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/sshkey"
	protocol "github.com/nipalab/nipa/internal/sshkey"
)

type loginExecutor interface {
	LoginWithUsernamePassword(ctx context.Context, host, username, password string) (*domain.LoginResult, error)
}

type sshLoginExecutor interface {
	BeginLoginSSHKey(ctx context.Context, host, email string) (*domain.SSHKeyChallenge, error)
	CompleteLoginSSHKey(ctx context.Context, host, email, nonce string, publicKey, signature []byte) (*domain.LoginResult, error)
}

type userInput interface {
	PromptUsernameAndPassword() (username, password string, err error)
}

type secureStorage interface {
	SaveToken(data *domain.LoginResult) error
	LoadToken(host string) (*domain.LoginResult, error)
}

// signerResolver returns the SSH signers to try for a login, in priority order.
type signerResolver func() ([]sshkey.Signer, error)

// dialedAddress is implemented by executors that know the address (with
// scheme) their transport is bound to.
type dialedAddress interface {
	Address() string
}

type Auth struct {
	loginExecutor  loginExecutor
	secureStorage  secureStorage
	userInput      userInput
	resolveSigners signerResolver
	cleartextOut   io.Writer
	cleartextOnce  sync.Once
	getenv         func(string) string
}

func NewAuth(executor loginExecutor, storage secureStorage, input userInput) *Auth {
	return &Auth{
		loginExecutor: executor,
		secureStorage: storage,
		userInput:     input,
		getenv:        os.Getenv,
	}
}

// WithSSHLogin enables SSH key login with the given signer resolver.
func (l *Auth) WithSSHLogin(resolve signerResolver) *Auth {
	l.resolveSigners = resolve
	return l
}

// WithCleartextWarning makes logins warn on w, once per Auth, when credentials
// go to a non-loopback host without TLS.
func (l *Auth) WithCleartextWarning(w io.Writer) *Auth {
	l.cleartextOut = w
	return l
}

// WarnIfCleartext prints the cleartext warning for address when enabled.
func (l *Auth) WarnIfCleartext(address string) {
	if l.cleartextOut == nil || !domain.IsCleartextRemote(address) {
		return
	}
	l.cleartextOnce.Do(func() {
		_, _ = fmt.Fprintf(l.cleartextOut, "warning: %s is reached without TLS; credentials and session tokens cross the network in cleartext (use an https:// server URL)\n", domain.HostForAddress(address))
	})
}

func (l *Auth) LoginWithUsernamePassword(ctx context.Context, address, username, password string) error {
	return l.LoginWithPassword(ctx, address, username, password, "", nil)
}

// LoginWithSSHKey logs in with a registered SSH key. The email is optional:
// when set it must match the account that owns the key, otherwise the key
// identifies the account.
func (l *Auth) LoginWithSSHKey(ctx context.Context, address, email string, signers []sshkey.Signer) error {
	if len(signers) == 0 {
		return domain.NewUserError("no SSH key available")
	}
	executor, ok := l.loginExecutor.(sshLoginExecutor)
	if !ok {
		return domain.NewUserError("SSH key login is not supported by this client")
	}

	host := domain.HostForAddress(address)
	email = strings.TrimSpace(email)
	loginResult, err := loginWithSSHKey(ctx, executor, host, email, signers)
	if err != nil {
		return err
	}
	loginResult.Email = email

	return l.secureStorage.SaveToken(loginResult)
}

// loginWithSSHKey runs the challenge-response login, trying each signer until
// one is accepted; a rejected key moves on to the next, while transport or
// server failures stop the attempt.
func loginWithSSHKey(ctx context.Context, executor sshLoginExecutor, host, email string, signers []sshkey.Signer) (*domain.LoginResult, error) {
	origin, err := protocol.CanonicalOrigin(host)
	if err != nil {
		return nil, domain.NewUserError(fmt.Sprintf("invalid server address %q", host))
	}
	var lastErr error
	for _, signer := range signers {
		challenge, err := executor.BeginLoginSSHKey(ctx, host, email)
		if err != nil {
			return nil, err
		}
		if challenge.Audience != origin {
			return nil, domain.NewUserError(fmt.Sprintf("server expects SSH login for %q but %q was dialed; refusing to sign", challenge.Audience, origin))
		}
		signature, err := signer.SignPayload(protocol.LoginPayload(origin, challenge.Nonce))
		if err != nil {
			lastErr = err
			continue
		}
		result, err := executor.CompleteLoginSSHKey(ctx, host, email, challenge.Nonce, signer.PublicKey().Marshal(), signature)
		if err != nil {
			var domErr *domain.Error
			if errors.As(err, &domErr) && domErr.Code == 400 {
				lastErr = err
				continue
			}
			return nil, err
		}
		return result, nil
	}
	if lastErr == nil {
		lastErr = domain.NewUserError("no SSH key available for login")
	}
	return nil, lastErr
}

func (l *Auth) isLoggedIn(host string) (bool, error) {
	token, err := l.secureStorage.LoadToken(host)
	if err != nil {
		return false, nil
	}

	parts := strings.Split(token.AccessToken, ".")
	if len(parts) != 3 {
		return false, domain.NewTokenError("invalid token format")
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false, domain.NewTokenError("invalid token payload")
	}

	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return false, domain.NewTokenError("invalid token claims")
	}

	return true, nil
}

// MakeSureLoggedIn logs in interactively unless a session is stored for the
// address. A service token in NIPA_SERVICE_TOKEN stands in for the session:
// nothing is prompted or stored.
func (l *Auth) MakeSureLoggedIn(ctx context.Context, address string) error {
	if token := envServiceToken(l.getenv); token != "" {
		return checkServiceToken(token)
	}
	host := domain.HostForAddress(address)
	if loggedIn, err := l.isLoggedIn(host); !loggedIn || err != nil {
		return l.loginInteractively(ctx, host)
	}
	return nil
}

// loginInteractively tries a registered SSH key first, which identifies its
// account on its own, and falls back to the interactive password prompt.
func (l *Auth) loginInteractively(ctx context.Context, host string) error {
	address := host
	if d, ok := l.loginExecutor.(dialedAddress); ok && d.Address() != "" {
		address = d.Address()
	}
	l.WarnIfCleartext(address)
	if l.resolveSigners != nil {
		if signers, err := l.resolveSigners(); err == nil && len(signers) > 0 {
			err := l.LoginWithSSHKey(ctx, host, "", signers)
			if err == nil || domain.IsMaintenance(err) {
				return err
			}
		}
	}
	if err := signInPaused(ctx, l.loginExecutor); err != nil {
		return err
	}

	username, password, err := l.userInput.PromptUsernameAndPassword()
	if err != nil {
		return err
	}
	return l.LoginWithUsernamePassword(ctx, host, username, password)
}
