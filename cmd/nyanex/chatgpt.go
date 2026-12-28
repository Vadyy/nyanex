package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Nyanex has its own ChatGPT plan grant. No Codex credential store or
// environment token is consulted, including on refresh and error paths.
const issuer = "https://auth.openai.com"
const resource = "https://api.openai.com/v1"
const registration = "dynamic_agent_client"
const planScope = "chatgpt.tokens.use.direct"

var loginRequired = errors.New("run nyanex codex-login on the receiver to authorize ChatGPT plan usage")
var planHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type grant struct {
	Access   string `json:"access_token"`
	Refresh  string `json:"refresh_token"`
	ID       string `json:"id_token"`
	Type     string `json:"token_type"`
	Scope    string `json:"scope"`
	Lifetime int64  `json:"expires_in"`
}
type registrationRecord struct {
	Host, Client, Subject string
	Expires               time.Time
	Grant                 grant
}

func (g grant) authorized() bool {
	return g.Access != "" && strings.EqualFold(g.Type, "Bearer") && slices.Contains(strings.Fields(g.Scope), planScope)
}

func (a *registrationRecord) exchange(client *http.Client, fields url.Values) error {
	fields.Set("client_id", a.Client)
	fields.Set("resource", resource)
	resp, err := client.PostForm(issuer+"/api/accounts/oauth/token", fields)
	if err != nil {
		return errors.New("could not reach ChatGPT sign-in")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return loginRequired
	}
	var g grant
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&g) != nil || g.Lifetime <= 0 {
		return errors.New("invalid ChatGPT grant")
	}
	if fields.Get("grant_type") == "refresh_token" {
		if g.Scope == "" {
			g.Scope = a.Grant.Scope
		}
		if g.Refresh == "" {
			g.Refresh = a.Grant.Refresh
		}
		// Only retain a previously verified identity hint.
		g.ID = a.Grant.ID
	}
	if !g.authorized() || g.Refresh == "" {
		return errors.New("ChatGPT plan usage was not authorized for Nyanex")
	}
	a.Grant = g
	a.Expires = time.Now().Add(time.Duration(g.Lifetime) * time.Second)
	return nil
}

func planAccess(dir string, client *http.Client) func() (string, error) {
	var mu sync.Mutex
	return func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		release, err := lock(dir, "chatgpt.lock")
		if err != nil {
			return "", err
		}
		defer release()
		path := filepath.Join(dir, "chatgpt.json")
		var a registrationRecord
		if load(path, &a) != nil || a.Subject == "" || a.Client == "" || !a.Grant.authorized() {
			return "", loginRequired
		}
		if time.Until(a.Expires) < time.Minute {
			if a.Grant.Refresh == "" {
				return "", loginRequired
			}
			if err = a.exchange(client, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {a.Grant.Refresh}}); err != nil {
				return "", err
			}
			if err = save(path, a); err != nil {
				return "", errors.New("cannot save renewed Nyanex sign-in")
			}
		}
		return a.Grant.Access, nil
	}
}

type attempt struct{ state, nonce, verifier, redirect string }

func (p attempt) authorize(a registrationRecord) string {
	q := url.Values{
		"response_type": {"code"}, "redirect_uri": {p.redirect}, "state": {p.state}, "nonce": {p.nonce},
		"scope": {"openid profile email offline_access resource.invoke " + planScope}, "resource": {resource},
		"code_challenge_method": {"S256"}, "code_challenge": {oauth2.S256ChallengeFromVerifier(p.verifier)},
		"ext_agent_host_id": {a.Host}, "client_id": {a.Client},
	}
	if a.Client == "" {
		q.Set("client_id", registration)
		q.Set("agent_name_hint", "Nyanex")
	}
	return issuer + "/api/accounts/authorize?" + q.Encode()
}

func (p attempt) complete(ctx context.Context, a *registrationRecord, q url.Values, client *http.Client, keys oidc.KeySet) error {
	if q.Get("state") != p.state || q.Get("error") != "" || q.Get("code") == "" {
		return errors.New("ChatGPT authorization canceled or invalid")
	}
	id := q.Get("client_id")
	if a.Client == "" {
		a.Client = id
	}
	if a.Client == "" || a.Client == registration || (id != "" && id != a.Client) {
		return errors.New("invalid Nyanex client registration")
	}
	err := a.exchange(client, url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "code_verifier": {p.verifier}, "redirect_uri": {p.redirect}})
	if err != nil {
		return err
	}
	verifier := oidc.NewVerifier(issuer, keys, &oidc.Config{ClientID: a.Client})
	token, err := verifier.Verify(ctx, a.Grant.ID)
	if err != nil || token.Nonce != p.nonce || token.Subject == "" || (a.Subject != "" && a.Subject != token.Subject) {
		return errors.New("ChatGPT sign-in identity verification failed")
	}
	a.Subject = token.Subject
	return nil
}

func planLogin(dir string, logout bool) error {
	release, err := lock(dir, "chatgpt.lock")
	if err != nil {
		return err
	}
	defer release()
	path := filepath.Join(dir, "chatgpt.json")
	var a registrationRecord
	if err = load(path, &a); err != nil && !os.IsNotExist(err) {
		return err
	}
	if logout {
		if a.Grant.Refresh == "" {
			return nil
		}
		revoked := false
		for i := 0; i < 2; i++ {
			resp, e := planHTTP.PostForm(issuer+"/api/accounts/oauth/revoke", url.Values{"token": {a.Grant.Refresh}, "token_type_hint": {"refresh_token"}, "client_id": {a.Client}})
			if e == nil {
				resp.Body.Close()
				revoked = resp.StatusCode == 200
				if resp.StatusCode < 500 {
					break
				}
			}
			if i == 0 {
				time.Sleep(time.Second)
			}
		}
		a.Grant = grant{}
		a.Expires = time.Time{}
		if err = save(path, a); err != nil {
			return err
		}
		if !revoked {
			return errors.New("signed out locally. Remote revocation unconfirmed. Disconnect Nyanex in ChatGPT Settings")
		}
		fmt.Println("Signed out of Nyanex.")
		return nil
	}
	if a.Host == "" {
		var b [16]byte
		rand.Read(b[:])
		b[6] = (b[6] & 15) | 64
		b[8] = (b[8] & 63) | 128
		a.Host = fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
		if err = save(path, a); err != nil {
			return err
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	p := attempt{rand.Text(), rand.Text(), oauth2.GenerateVerifier(), "http://" + l.Addr().String() + "/auth/callback"}
	callback := make(chan url.Values, 1)
	server := http.Server{ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 16384, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.Host != l.Addr().String() || r.URL.Path != "/auth/callback" || q.Get("state") != p.state {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		fmt.Fprintln(w, "Return to the Nyanex terminal to check the sign-in result. You can close this tab.")
		select {
		case callback <- q:
		default:
		}
	})}
	defer server.Close()
	go server.Serve(l)
	fmt.Println("Continue with ChatGPT to let approved Nyanex projects use your ChatGPT plan and available credits. Open this link on the receiver within five minutes.")
	fmt.Println(p.authorize(a))
	select {
	case q := <-callback:
		ctx, cancel := context.WithTimeout(oidc.ClientContext(context.Background(), planHTTP), 45*time.Second)
		defer cancel()
		keys := oidc.NewRemoteKeySet(ctx, issuer+"/.well-known/jwks.json")
		if err = p.complete(ctx, &a, q, planHTTP, keys); err != nil {
			return err
		}
		if err = save(path, a); err != nil {
			return err
		}
		fmt.Println("ChatGPT plan connected to Nyanex. Manage usage in ChatGPT Settings.")
		return nil
	case <-time.After(5 * time.Minute):
		return errors.New("ChatGPT sign-in timed out")
	}
}
