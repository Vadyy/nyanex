package main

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
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

type planTransport func(*http.Request) (*http.Response, error)

func (f planTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPlanGrant(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "host-secret")
	t.Setenv("CODEX_ACCESS_TOKEN", "host-secret")
	p := attempt{"state", "nonce", "verifier", "http://127.0.0.1:34567/auth/callback"}
	a := registrationRecord{Host: "host"}
	u, err := url.Parse(p.authorize(a))
	if err != nil || u.Query().Get("client_id") != registration || u.Query().Get("code_challenge_method") != "S256" || strings.Contains(u.String(), "verifier") {
		t.Fatal("incorrect registration")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}
	enc := base64.RawURLEncoding.EncodeToString
	claims, _ := json.Marshal(map[string]any{"aud": "client", "iss": issuer, "sub": "test", "nonce": p.nonce, "exp": time.Now().Add(time.Hour).Unix()})
	signing := enc([]byte(`{"alg":"RS256"}`)) + "." + enc(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	g := grant{Access: "access", Refresh: "refresh", ID: signing + "." + enc(sig), Type: "Bearer", Lifetime: 3600, Scope: planScope}
	calls := 0
	client := &http.Client{Transport: planTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != issuer+"/api/accounts/oauth/token" || r.FormValue("client_id") != "client" || r.FormValue("resource") != resource {
			t.Fatal("unexpected exchange")
		}
		if r.FormValue("grant_type") == "refresh_token" {
			if r.FormValue("refresh_token") != "refresh" {
				t.Fatal("incorrect refresh")
			}
			g = grant{Access: "renewed", Refresh: "rotated", Lifetime: 3600, Type: "Bearer"}
		} else if r.FormValue("code_verifier") != p.verifier || r.FormValue("redirect_uri") != p.redirect {
			t.Fatal("missing PKCE or redirect")
		}
		raw, _ := json.Marshal(g)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})}
	access := planAccess(dir, client)
	if _, err = access(); !errors.Is(err, loginRequired) {
		t.Fatal("unexpected ambient login")
	}
	q := url.Values{"state": {"wrong"}, "client_id": {"client"}, "code": {"code"}}
	if p.complete(context.Background(), &a, q, client, keys) == nil || calls != 0 {
		t.Fatal("accepted wrong state")
	}
	q.Set("state", "state")
	wrong := p
	wrong.nonce = "wrong"
	trial := a
	if wrong.complete(context.Background(), &trial, q, client, keys) == nil {
		t.Fatal("accepted wrong nonce")
	}
	g.Scope = "openid"
	trial = a
	if p.complete(context.Background(), &trial, q, client, keys) == nil {
		t.Fatal("accepted identity without plan scope")
	}
	g.Scope = planScope
	if err = p.complete(context.Background(), &a, q, client, keys); err != nil {
		t.Fatal(err)
	}
	if a.Subject != "test" || !strings.Contains(p.authorize(a), "client_id=client") {
		t.Fatal("registration not retained")
	}
	path := filepath.Join(dir, "chatgpt.json")
	a.Expires = time.Now()
	if err = save(path, a); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if token, err := access(); err != nil || token != "renewed" {
			t.Fatal("did not refresh")
		}
	}
	if calls != 4 || load(path, &a) != nil || a.Grant.Refresh != "rotated" {
		t.Fatal("refresh did not rotate once")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe storage permissions")
	}
}
