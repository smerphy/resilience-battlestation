// Package auth authenticates API requests from a bearer token.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

// Roles. A principal holds any combination; any role grants read access.
const (
	// RoleViewer can read the graph and registry.
	RoleViewer = "viewer"
	// RoleEditor can propose designations and tolerances and attest to maps.
	RoleEditor = "editor"
	// RoleApprover can approve, reject and end designations and tolerances.
	RoleApprover = "approver"
)

// Principal is the authenticated caller.
type Principal struct {
	Subject string   `json:"subject"`
	Email   string   `json:"email,omitempty"`
	Roles   []string `json:"roles"`
}

// Name is how the principal is recorded against what they do. It prefers the
// email address because approvers and auditors need to recognise it.
func (p Principal) Name() string {
	if p.Email != "" {
		return p.Email
	}
	return p.Subject
}

// Can reports whether the principal holds the role. Holding any role implies
// viewer.
func (p Principal) Can(role string) bool {
	if role == RoleViewer {
		return len(p.Roles) > 0
	}
	return slices.Contains(p.Roles, role)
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

// OIDCConfig configures token verification and role mapping.
type OIDCConfig struct {
	Issuer   string
	Audience string
	// RolesClaim names the claim listing the caller's roles or groups. It may
	// hold an array of strings or one space- or comma-separated string.
	RolesClaim string
	// RoleMap translates claim values to roles. Values without an entry are
	// ignored. When empty, the claim must contain the role names themselves.
	RoleMap map[string]string
}

// OIDC verifies JWTs issued by an OpenID Connect provider.
type OIDC struct {
	verifier *oidc.IDTokenVerifier
	cfg      OIDCConfig
}

// NewOIDC discovers the issuer's keys. The token's audience must include the
// configured audience, and its signature, issuer and expiry are checked on
// every call.
func NewOIDC(ctx context.Context, cfg OIDCConfig) (*OIDC, error) {
	provider, err := oidc.NewProvider(ctx, cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("discover oidc issuer %s: %w", cfg.Issuer, err)
	}
	if cfg.RolesClaim == "" {
		cfg.RolesClaim = "roles"
	}
	if len(cfg.RoleMap) == 0 {
		cfg.RoleMap = map[string]string{RoleViewer: RoleViewer, RoleEditor: RoleEditor, RoleApprover: RoleApprover}
	}
	return &OIDC{verifier: provider.Verifier(&oidc.Config{ClientID: cfg.Audience}), cfg: cfg}, nil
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
	var claims map[string]any
	if err := verified.Claims(&claims); err != nil {
		return Principal{}, fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}
	email, _ := claims["email"].(string)
	return Principal{Subject: verified.Subject, Email: email, Roles: o.roles(claims[o.cfg.RolesClaim])}, nil
}

func (o *OIDC) roles(claim any) []string {
	var values []string
	switch v := claim.(type) {
	case string:
		values = strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' })
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				values = append(values, s)
			}
		}
	}
	roles := []string{}
	for _, value := range values {
		if role, ok := o.cfg.RoleMap[value]; ok && !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	slices.Sort(roles)
	return roles
}

// DevTokens accepts fixed shared secrets. It exists for local development and
// tests only; production deployments use OIDC.
type DevTokens struct {
	principals map[[sha256.Size]byte]Principal
}

// NewDevTokens returns an authenticator with two identities, so the
// four-eyes rule can be exercised locally: token acts as an editor and
// approver, and approverToken, when set, as a second approver.
func NewDevTokens(token, approverToken string) *DevTokens {
	d := &DevTokens{principals: map[[sha256.Size]byte]Principal{
		sha256.Sum256([]byte(token)): {Subject: "dev-editor", Roles: []string{RoleApprover, RoleEditor, RoleViewer}},
	}}
	if approverToken != "" && approverToken != token {
		d.principals[sha256.Sum256([]byte(approverToken))] = Principal{
			Subject: "dev-approver", Roles: []string{RoleApprover, RoleViewer},
		}
	}
	return d
}

// Authenticate implements Authenticator.
func (d *DevTokens) Authenticate(_ context.Context, token string) (Principal, error) {
	// Compare digests so timing does not reveal a token or its length.
	got := sha256.Sum256([]byte(token))
	var match Principal
	found := 0
	for digest, principal := range d.principals {
		if subtle.ConstantTimeCompare(got[:], digest[:]) == 1 {
			match = principal
			found = 1
		}
	}
	if found != 1 {
		return Principal{}, ErrUnauthenticated
	}
	return match, nil
}
