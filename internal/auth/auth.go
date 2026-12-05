// Package auth authenticates API requests from a bearer token.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

// Principal is the authenticated caller.
type Principal struct {
	Subject string
	Email   string
}

// ErrUnauthenticated means the token was missing, malformed or rejected.
var ErrUnauthenticated = errors.New("unauthenticated")

// Authenticator turns a raw bearer token into a Principal.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (Principal, error)
}

type principalKey struct{}

// PrincipalFrom returns the authenticated principal for the request context.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// Middleware rejects requests without a valid bearer token. onReject writes
// the 401 response, so the API controls its own error format.
func Middleware(a Authenticator, onReject http.HandlerFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
			token = strings.TrimSpace(token)
			if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
				w.Header().Set("WWW-Authenticate", `Bearer`)
				onReject(w, r)
				return
			}
			principal, err := a.Authenticate(r.Context(), token)
			if err != nil {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				onReject(w, r)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal)))
		})
	}
}

// OIDC verifies JWTs issued by an OpenID Connect provider.
type OIDC struct {
	verifier *oidc.IDTokenVerifier
}

// NewOIDC discovers the issuer's keys. The token's audience must include
// audience, and its signature, issuer and expiry are checked on every call.
func NewOIDC(ctx context.Context, issuer, audience string) (*OIDC, error) {
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("discover oidc issuer %s: %w", issuer, err)
	}
	return &OIDC{verifier: provider.Verifier(&oidc.Config{ClientID: audience})}, nil
}

// Authenticate implements Authenticator.
func (o *OIDC) Authenticate(ctx context.Context, token string) (Principal, error) {
	verified, err := o.verifier.Verify(ctx, token)
	if err != nil {
		return Principal{}, fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}
	if verified.Subject == "" {
		return Principal{}, fmt.Errorf("%w: token has no subject", ErrUnauthenticated)
	}
	var claims struct {
		Email string `json:"email"`
	}
	if err := verified.Claims(&claims); err != nil {
		return Principal{}, fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}
	return Principal{Subject: verified.Subject, Email: claims.Email}, nil
}

// DevToken accepts one shared secret. It exists for local development and
// tests only; production deployments use OIDC.
type DevToken struct {
	digest [sha256.Size]byte
}

// NewDevToken returns an authenticator that accepts exactly token.
func NewDevToken(token string) *DevToken {
	return &DevToken{digest: sha256.Sum256([]byte(token))}
}

// Authenticate implements Authenticator.
func (d *DevToken) Authenticate(_ context.Context, token string) (Principal, error) {
	// Compare digests so timing does not reveal the token or its length.
	got := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(got[:], d.digest[:]) != 1 {
		return Principal{}, ErrUnauthenticated
	}
	return Principal{Subject: "dev-token"}, nil
}
