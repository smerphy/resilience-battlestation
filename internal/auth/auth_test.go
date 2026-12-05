package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// fakeIssuer is a minimal OpenID Connect provider: discovery plus JWKS.
type fakeIssuer struct {
	server *httptest.Server
	signer jose.Signer
}

func newFakeIssuer(t *testing.T) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}

	f := &fakeIssuer{signer: signer}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.server.URL,
			"jwks_uri":                              f.server.URL + "/keys",
			"authorization_endpoint":                f.server.URL + "/authorize",
			"token_endpoint":                        f.server.URL + "/token",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"},
		}})
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeIssuer) token(t *testing.T, signer jose.Signer, issuer, audience, subject string, expiry time.Time) string {
	t.Helper()
	raw, err := jwt.Signed(signer).
		Claims(jwt.Claims{
			Issuer:   issuer,
			Subject:  subject,
			Audience: jwt.Audience{audience},
			IssuedAt: jwt.NewNumericDate(time.Now().Add(-time.Minute)),
			Expiry:   jwt.NewNumericDate(expiry),
		}).
		Claims(map[string]any{"email": "resilience.lead@haldenvale.example", "groups": []string{"grp-resilience", "grp-unrelated", "grp-board"}}).
		Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestOIDCAuthenticate(t *testing.T) {
	issuer := newFakeIssuer(t)
	ctx := context.Background()
	authn, err := NewOIDC(ctx, OIDCConfig{
		Issuer: issuer.server.URL, Audience: "battlestation", RolesClaim: "groups",
		RoleMap: map[string]string{"grp-resilience": RoleEditor, "grp-board": RoleApprover},
	})
	if err != nil {
		t.Fatal(err)
	}
	valid := time.Now().Add(time.Hour)

	principal, err := authn.Authenticate(ctx, issuer.token(t, issuer.signer, issuer.server.URL, "battlestation", "user-1", valid))
	if err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
	if principal.Subject != "user-1" || principal.Name() != "resilience.lead@haldenvale.example" {
		t.Errorf("unexpected principal: %+v", principal)
	}
	if !principal.Can(RoleEditor) || !principal.Can(RoleApprover) || !principal.Can(RoleViewer) || len(principal.Roles) != 2 {
		t.Errorf("unexpected roles: %v", principal.Roles)
	}

	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	forged, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: otherKey, KeyID: "k1"}}, nil)

	rejected := map[string]string{
		"wrong audience":  issuer.token(t, issuer.signer, issuer.server.URL, "another-app", "user-1", valid),
		"wrong issuer":    issuer.token(t, issuer.signer, "https://evil.example", "battlestation", "user-1", valid),
		"expired":         issuer.token(t, issuer.signer, issuer.server.URL, "battlestation", "user-1", time.Now().Add(-time.Minute)),
		"forged":          issuer.token(t, forged, issuer.server.URL, "battlestation", "user-1", valid),
		"missing subject": issuer.token(t, issuer.signer, issuer.server.URL, "battlestation", "", valid),
		"not a jwt":       "garbage",
	}
	for name, token := range rejected {
		if _, err := authn.Authenticate(ctx, token); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: got %v, want ErrUnauthenticated", name, err)
		}
	}
}

func TestDevTokens(t *testing.T) {
	const editor, approver = "a-long-development-token-0123456789", "another-development-token-9876543210"
	authn := NewDevTokens(editor, approver)
	ctx := context.Background()

	p, err := authn.Authenticate(ctx, editor)
	if err != nil || p.Subject != "dev-editor" || !p.Can(RoleEditor) || !p.Can(RoleApprover) {
		t.Errorf("editor token: %+v, %v", p, err)
	}
	p, err = authn.Authenticate(ctx, approver)
	if err != nil || p.Subject != "dev-approver" || p.Can(RoleEditor) || !p.Can(RoleApprover) || !p.Can(RoleViewer) {
		t.Errorf("approver token: %+v, %v", p, err)
	}
	for _, bad := range []string{"", "a-long-development-token", editor + "x"} {
		if _, err := authn.Authenticate(ctx, bad); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("token %q: got %v, want ErrUnauthenticated", bad, err)
		}
	}
	if (Principal{Subject: "nobody"}).Can(RoleViewer) {
		t.Error("a principal with no roles must not be a viewer")
	}
}

func TestMiddleware(t *testing.T) {
	const token = "a-long-development-token-0123456789"
	handler := Middleware(NewDevTokens(token, ""), func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := PrincipalFrom(r.Context()); !ok || p.Subject == "" {
			t.Error("principal missing from context")
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	cases := []struct {
		name   string
		header string
		want   int
	}{
		{"no header", "", http.StatusUnauthorized},
		{"wrong scheme", "Basic " + token, http.StatusUnauthorized},
		{"empty token", "Bearer ", http.StatusUnauthorized},
		{"wrong token", "Bearer nope", http.StatusUnauthorized},
		{"valid", "Bearer " + token, http.StatusNoContent},
		{"scheme is case-insensitive", "bearer " + token, http.StatusNoContent},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if tc.header != "" {
			req.Header.Set("Authorization", tc.header)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, rec.Code, tc.want)
		}
		if tc.want == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s: missing WWW-Authenticate header", tc.name)
		}
	}
}
