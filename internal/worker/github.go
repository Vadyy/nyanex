package worker

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// CONNECT preserves end-to-end TLS. GitHub receives the guest's credentials
// and enforces repository and API permissions on each operation.
func githubHost(authority string) bool {
	host, port, e := net.SplitHostPort(authority)
	if e != nil || port != "443" {
		return false
	}
	switch host {
	case "github.com", "api.github.com", "gist.github.com", "uploads.github.com", "codeload.github.com", "raw.githubusercontent.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com":
		return true
	}
	return false
}
func dialGitHub(ctx context.Context, authority string) (net.Conn, error) {
	host, _, _ := net.SplitHostPort(authority)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil {
		return nil, e
	}
	var dial net.Dialer
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
			continue
		}
		c, e := dial.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), "443"))
		if e == nil {
			return c, nil
		}
	}
	return nil, errors.New("no reachable public GitHub endpoint")
}
func githubGateway(next http.Handler, dial func(context.Context, string) (net.Conn, error)) http.Handler {
	slots := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			next.ServeHTTP(w, r)
			return
		}
		if !githubHost(r.Host) || r.RequestURI != r.Host {
			http.Error(w, "only GitHub HTTPS endpoints are available", 403)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "session connection limit", 429)
			return
		}
		upstream, e := dial(r.Context(), r.Host)
		if e != nil {
			http.Error(w, "GitHub unavailable from server", 502)
			return
		}
		defer upstream.Close()
		guest, rw, e := http.NewResponseController(w).Hijack()
		if e != nil {
			return
		}
		defer guest.Close()
		stop := context.AfterFunc(r.Context(), func() { upstream.Close(); guest.Close() })
		defer stop()
		if _, e = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); e != nil {
			return
		}
		if rw.Flush() != nil {
			return
		}
		done := make(chan struct{})
		go func() {
			io.Copy(upstream, rw.Reader)
			if c, ok := upstream.(*net.TCPConn); ok {
				c.CloseWrite()
			}
			close(done)
		}()
		io.Copy(guest, upstream)
		guest.Close()
		upstream.Close()
		<-done
	})
}
