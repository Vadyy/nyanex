package worker

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGitHubTunnelScope(t *testing.T) {
	for _, authority := range []string{"github.com:443", "api.github.com:443", "uploads.github.com:443"} {
		if !githubHost(authority) {
			t.Fatal(authority)
		}
	}
	for _, authority := range []string{"chatgpt.com:443", "auth.openai.com:443", "api.openai.com:443", "localhost:443", "github.com:22", "github.com.example.net:443", "127.0.0.1:443", "api.github.com:443@evil.test:443"} {
		gateway := githubGateway(nil, func(context.Context, string) (net.Conn, error) {
			t.Fatal("dialed disallowed endpoint")
			return nil, nil
		})
		r := httptest.NewRequest(http.MethodConnect, "http://example.test", nil)
		r.Host = authority
		r.RequestURI = authority
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", authority, w.Code)
		}
	}
}
