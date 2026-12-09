package server

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/mystman/local-llm-tutor/internal/tenant"
)

const (
	testIssuer = "http://localhost:5556/dex"
	testClient = "tutor-web"
)

// signToken makes an RS256 token, as Dex does, signed with key.
func signToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	enc := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signed := enc(map[string]string{"alg": "RS256", "typ": "JWT"}) + "." + enc(claims)
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// goodClaims are the claims of a valid token for School A; each test case
// changes one of them.
func goodClaims() map[string]any {
	now := time.Now()
	return map[string]any{
		"iss":    testIssuer,
		"aud":    testClient,
		"sub":    "alice",
		"iat":    now.Unix(),
		"exp":    now.Add(time.Hour).Unix(),
		"groups": []string{"School A"},
	}
}

func TestRequireToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}
	verifier := oidc.NewVerifier(testIssuer, keys, &oidc.Config{ClientID: testClient})
	lookup := func(_ context.Context, name string) (string, bool, error) {
		switch name {
		case "School A":
			return "id-a", true, nil
		case "broken":
			return "", false, errors.New("database down")
		}
		return "", false, nil
	}
	with := func(change func(map[string]any)) string {
		c := goodClaims()
		change(c)
		return signToken(t, key, c)
	}

	cases := []struct {
		name       string
		header     string // the Authorization header; empty means none
		wantStatus int
		wantTenant string // the tenant ID the next handler sees; empty when it must not run
		wantAuth   string // the WWW-Authenticate header
	}{
		{"valid token, School A", "Bearer " + with(func(map[string]any) {}), http.StatusOK, "id-a", ""},
		{"scheme in lower case", "bearer " + with(func(map[string]any) {}), http.StatusOK, "id-a", ""},
		{"no header", "", http.StatusUnauthorized, "", "Bearer"},
		{"not Bearer", "Basic YWxpY2U6cHc=", http.StatusUnauthorized, "", "Bearer"},
		{"Bearer with no token", "Bearer ", http.StatusUnauthorized, "", "Bearer"},
		{"not a JWT", "Bearer hello", http.StatusUnauthorized, "", `Bearer error="invalid_token"`},
		{"signed with another key", "Bearer " + signToken(t, otherKey, goodClaims()), http.StatusUnauthorized, "", `Bearer error="invalid_token"`},
		{"wrong issuer", "Bearer " + with(func(c map[string]any) { c["iss"] = "http://localhost:9999/dex" }), http.StatusUnauthorized, "", `Bearer error="invalid_token"`},
		{"issued for another client", "Bearer " + with(func(c map[string]any) { c["aud"] = "other-app" }), http.StatusUnauthorized, "", `Bearer error="invalid_token"`},
		{"expired", "Bearer " + with(func(c map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() }), http.StatusUnauthorized, "", `Bearer error="invalid_token"`},
		{"no groups claim", "Bearer " + with(func(c map[string]any) { delete(c, "groups") }), http.StatusForbidden, "", ""},
		{"two groups", "Bearer " + with(func(c map[string]any) { c["groups"] = []string{"School A", "School B"} }), http.StatusForbidden, "", ""},
		{"unknown tenant", "Bearer " + with(func(c map[string]any) { c["groups"] = []string{"School Z"} }), http.StatusForbidden, "", ""},
		{"lookup fails", "Bearer " + with(func(c map[string]any) { c["groups"] = []string{"broken"} }), http.StatusServiceUnavailable, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen string
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id, ok := tenant.From(r.Context())
				if !ok {
					t.Error("next handler ran without a tenant")
				}
				if name, _ := tenant.Name(r.Context()); name != "School A" {
					t.Errorf("tenant name = %q, want %q", name, "School A")
				}
				seen = id
			})
			req := httptest.NewRequest(http.MethodPost, "/ask", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			RequireToken(next, verifier, lookup, logger).ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d (body %s)", rec.Code, tc.wantStatus, rec.Body)
			}
			if seen != tc.wantTenant {
				t.Errorf("next handler saw tenant %q, want %q", seen, tc.wantTenant)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != tc.wantAuth {
				t.Errorf("WWW-Authenticate = %q, want %q", got, tc.wantAuth)
			}
		})
	}
}

// An X-Tenant header must not get a request past the token check, and must not
// choose the tenant when the token names another one.
func TestRequireTokenIgnoresXTenant(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}
	verifier := oidc.NewVerifier(testIssuer, keys, &oidc.Config{ClientID: testClient})
	lookup := func(_ context.Context, name string) (string, bool, error) {
		return map[string]string{"School A": "id-a", "School B": "id-b"}[name], name == "School A" || name == "School B", nil
	}
	var seen string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = tenant.From(r.Context())
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := RequireToken(next, verifier, lookup, logger)

	req := httptest.NewRequest(http.MethodPost, "/ask", nil)
	req.Header.Set("X-Tenant", "School B")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("X-Tenant without a token: status = %d, want 401", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/ask", nil)
	req.Header.Set("X-Tenant", "School B")
	req.Header.Set("Authorization", "Bearer "+signToken(t, key, goodClaims()))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || seen != "id-a" {
		t.Errorf("token for School A with X-Tenant School B: status %d, tenant %q; want 200 and id-a", rec.Code, seen)
	}
}
