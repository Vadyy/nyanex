package worker

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestInferenceBoundary(t *testing.T) {
	calls := 0
	transport := roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://api.anthropic.com/v1/messages?beta=true" || r.Header.Get("Authorization") != "Bearer owner" || r.Header.Get("X-Api-Key") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("unexpected upstream request")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: hello\n\n"))}, nil
	})
	h := VM{Claude: true}.inference("ephemeral", func() (string, error) { return "owner", nil }, &http.Client{Transport: transport})
	for _, tc := range []struct {
		path, auth string
		code       int
	}{{"/v1/messages", "wrong", 403}, {"/login", "ephemeral", 404}, {"/v1/messages?beta=true&target=localhost", "ephemeral", 200}} {
		r := httptest.NewRequest("POST", tc.path, strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+tc.auth)
		r.Header.Set("X-Api-Key", "ignore")
		r.Header.Set("Cookie", "ignore")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code || strings.Contains(w.Body.String(), "owner") {
			t.Fatal(tc, w.Code)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestBootLogLimit(t *testing.T) {
	var sink strings.Builder
	log := limitedLog{w: &sink, remaining: 5}
	for _, s := range []string{"abc", "def", "ghi"} {
		if n, e := log.Write([]byte(s)); n != len(s) || e != nil {
			t.Fatal(n, e)
		}
	}
	if sink.String() != "abcde" {
		t.Fatal("log exceeded diagnostic budget")
	}
}
