package worker

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Only the host reads Claude Code's Linux account profile. The CLI owns
// sign-in and refresh. Never serialize this profile onto a virtual disk.
func accountAccess() (string, error) {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, e := os.UserHomeDir()
		if e != nil {
			return "", e
		}
		dir = filepath.Join(home, ".claude")
	}
	f, e := os.Open(filepath.Join(dir, ".credentials.json"))
	if e != nil {
		return "", errors.New("sign in on the receiver with claude auth login --claudeai")
	}
	defer f.Close()
	var profile struct {
		OAuth struct {
			Access string `json:"accessToken"`
		} `json:"claudeAiOauth"`
	}
	if json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&profile) != nil || profile.OAuth.Access == "" {
		return "", errors.New("no Claude account login found in the host CLI profile")
	}
	return profile.OAuth.Access, nil
}

func (v VM) inference(session string, access func() (string, error), client *http.Client) http.Handler {
	slots := make(chan struct{}, 3)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		valid := r.RequestURI == "/v1/responses"
		if v.Claude {
			valid = r.URL.Path == "/v1/messages" || r.URL.Path == "/v1/messages/count_tokens"
		}
		if r.Method != "POST" || !valid {
			http.Error(w, "unavailable", 404)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+session)) != 1 {
			http.Error(w, "session required", 403)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "session request limit", 429)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
		var req *http.Request
		var e error
		if v.Claude {
			target := "https://api.anthropic.com" + r.URL.Path
			if r.URL.Query().Get("beta") == "true" {
				target += "?beta=true"
			}
			req, e = http.NewRequestWithContext(r.Context(), "POST", target, r.Body)
			if e == nil {
				req.ContentLength = r.ContentLength
				for _, k := range []string{"Content-Type", "Accept", "Anthropic-Version", "Anthropic-Beta", "User-Agent", "X-App"} {
					if value := r.Header.Get(k); value != "" {
						req.Header.Set(k, value)
					}
				}
			}
		} else {
			req, e = codexRequest(r)
		}
		if e != nil {
			http.Error(w, "invalid or unsupported inference request", 400)
			return
		}
		token, e := access()
		if e != nil || token == "" {
			http.Error(w, "check the receiver's "+v.Name()+" sign-in", 503)
			return
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, e := client.Do(req)
		if e != nil {
			msg := v.Name() + " upstream unavailable"
			var verify *tls.CertificateVerificationError
			var netErr *net.OpError
			switch {
			case errors.As(e, &verify):
				msg += " (TLS certificate verification failed)"
			case errors.Is(e, context.DeadlineExceeded):
				msg += " (request timed out)"
			case errors.As(e, &netErr):
				msg += " (" + netErr.Op + " failed)"
			case errors.Is(e, io.EOF):
				msg += " (connection closed)"
			}
			http.Error(w, msg, 502)
			return
		}
		defer resp.Body.Close()
		// Provider error bodies can include account or credential details.
		if !v.Claude && resp.StatusCode != http.StatusOK {
			http.Error(w, "Codex request failed. Check Nyanex plan access and model availability on the receiver.", resp.StatusCode)
			return
		}
		for _, k := range []string{"Content-Type", "Retry-After", "Request-Id"} {
			if v := resp.Header.Get(k); v != "" {
				w.Header().Set(k, v)
			}
		}
		if resp.StatusCode == 401 {
			http.Error(w, "The receiver's Claude login needs renewal. Open Claude Code on the host, then retry.", 401)
			return
		}
		w.WriteHeader(resp.StatusCode)
		rc := http.NewResponseController(w)
		buf := make([]byte, 16384)
		for {
			n, e := resp.Body.Read(buf)
			if n > 0 {
				if _, we := w.Write(buf[:n]); we != nil {
					return
				}
				if rc.Flush() != nil {
					return
				}
			}
			if e != nil {
				return
			}
		}
	})
}
func (v VM) serveGateway(ctx context.Context, l net.Listener) (string, func(), error) {
	var nonce [32]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return "", nil, e
	}
	session := hex.EncodeToString(nonce[:])
	if v.Claude {
		session = "sk-ant-oat01-" + session
	}
	client := &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	inference := v.inference(session, v.access, client)
	if v.Chat {
		session = ""
		inference = http.NotFoundHandler()
	}
	s := &http.Server{Handler: githubGateway(inference, dialGitHub), ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 32768, BaseContext: func(net.Listener) context.Context { return ctx }}
	go s.Serve(l)
	return session, func() { s.Close(); client.CloseIdleConnections() }, nil
}
