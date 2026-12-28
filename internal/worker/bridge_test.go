package worker

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

func TestInferenceStreamsAlongsideTerminal(t *testing.T) {
	a, b := net.Pipe()
	host, e := yamux.Server(a, muxConfig())
	if e != nil {
		t.Fatal(e)
	}
	defer host.Close()
	guest, e := yamux.Client(b, muxConfig())
	if e != nil {
		t.Fatal(e)
	}
	defer guest.Close()
	term, e := guest.Open()
	if e != nil {
		t.Fatal(e)
	}
	peer, e := host.Accept()
	if e != nil {
		t.Fatal(e)
	}
	release := make(chan struct{})
	defer close(release)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "first\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
		io.WriteString(w, "done")
	})}
	go server.Serve(host)
	defer server.Close()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	go bridgeInference(l, guest)
	client := &http.Client{Timeout: 4 * time.Second}
	resp, e := client.Get("http://" + l.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	if line, e := bufio.NewReader(resp.Body).ReadString('\n'); e != nil || line != "first\n" {
		t.Fatal(line, e)
	}
	term.SetDeadline(time.Now().Add(time.Second))
	peer.SetDeadline(time.Now().Add(time.Second))
	if _, e = term.Write([]byte("key")); e != nil {
		t.Fatal(e)
	}
	var key [3]byte
	if _, e = io.ReadFull(peer, key[:]); e != nil || string(key[:]) != "key" {
		t.Fatal(key, e)
	}
}
