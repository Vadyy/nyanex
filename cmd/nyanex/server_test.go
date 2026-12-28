package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"nyanex/internal/worker"
)

type echoVM struct {
	boots atomic.Int32
	exits chan struct{}
}

func (vm *echoVM) Run(ctx context.Context, id string, in <-chan worker.Input, emit func(worker.Event), write func([]byte) error) error {
	vm.boots.Add(1)
	defer func() { vm.exits <- struct{}{} }()
	emit(worker.Event{Kind: "usage", Text: "CPU 5% · RAM 300 MiB"})
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case i := <-in:
			if err := write(i.Data); err != nil {
				return err
			}
		}
	}
}
func TestProjectLifecycle(t *testing.T) {
	dir := t.TempDir()
	vm := &echoVM{exits: make(chan struct{}, 5)}
	h, e := openHub(dir, vm)
	if e != nil {
		t.Fatal(e)
	}
	sc, pin, e := identity(dir)
	if e != nil {
		t.Fatal(e)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{sc}, ClientAuth: tls.RequireAnyClientCert}
	srv.StartTLS()
	defer srv.Close()
	device := func() *Client {
		cert, id, e := identity(t.TempDir())
		if e != nil {
			t.Fatal(e)
		}
		return &Client{ClientConfig{Address: strings.TrimPrefix(srv.URL, "https://"), Pin: pin, Name: "laptop"}, &http.Client{Transport: &http.Transport{TLSClientConfig: pinned(cert, pin)}}, id}
	}
	c := device()
	other := device()
	status := func(c *Client) Snapshot {
		s, e := c.call("status", nil)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	pair := func(c *Client) {
		if _, e := c.call("pair", &Action{Name: "laptop"}); e != nil {
			t.Fatal(e)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	dial := func(c *Client, id string) (*websocket.Conn, int) {
		ws, r, e := websocket.Dial(ctx, "wss://"+c.cfg.Address+"/v1/terminal?project="+id, &websocket.DialOptions{HTTPClient: c.http})
		if e != nil {
			if r == nil {
				t.Fatal(e)
			}
			return nil, r.StatusCode
		}
		return ws, 101
	}
	mustEnd := func() {
		select {
		case <-vm.exits:
		case <-time.After(2 * time.Second):
			t.Fatal("worker survived disconnect/revocation")
		}
		for i := 0; i < 100; i++ {
			if !status(c).Projects[0].Busy {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("worker status still running")
	}
	pair(c)
	pair(other)
	if _, e = c.call("projects", &Action{Name: "demo"}); e == nil {
		t.Fatal("unapproved device created project")
	}
	if e = h.decide(c.id, true); e != nil {
		t.Fatal(e)
	}
	if e = h.decide(other.id, true); e != nil {
		t.Fatal(e)
	}
	if _, e = c.call("projects", &Action{Name: "demo"}); e != nil {
		t.Fatal(e)
	}
	id := status(c).Projects[0].ID
	if _, code := dial(c, id); code != 403 {
		t.Fatal("pending project launched")
	}
	if e = h.decide(id, true); e != nil {
		t.Fatal(e)
	}
	if _, code := dial(other, id); code != 403 {
		t.Fatal("other device attached")
	}
	if len(status(other).Projects) != 0 || vm.boots.Load() != 0 {
		t.Fatal("project isolation or idle startup")
	}
	ws, code := dial(c, id)
	if code != 101 {
		t.Fatal(code)
	}
	for _, action := range []string{"projects/rename", "projects/delete"} {
		for _, client := range []*Client{c, other} {
			if _, e = client.call(action, &Action{Project: id, Name: "demo"}); e == nil {
				t.Fatal("busy/foreign edit", action)
			}
		}
	}
	for _, msg := range []string{"first prompt", "second prompt"} {
		b, _ := json.Marshal(worker.Input{Data: []byte(msg)})
		if e = ws.Write(ctx, websocket.MessageText, b); e != nil {
			t.Fatal(e)
		}
		typ, body, e := ws.Read(ctx)
		if e != nil || typ != websocket.MessageBinary || string(body) != msg {
			t.Fatal(typ, string(body), e)
		}
	}
	if vm.boots.Load() != 1 || status(c).Projects[0].Usage == "" {
		t.Fatal("worker lifetime or resource telemetry")
	}
	if _, code = dial(c, id); code != 409 {
		t.Fatal("concurrent VM should be rejected")
	}
	ws.CloseNow()
	mustEnd()
	ws, code = dial(c, id)
	if code != 101 {
		t.Fatal(code)
	}
	if e = h.decide(id, false); e != nil {
		t.Fatal(e)
	}
	mustEnd()
	ws.CloseNow()
	if _, code = dial(c, id); code != 403 {
		t.Fatal("revoked project reattached")
	}
	if _, e = c.call("projects", &Action{Name: "second"}); e != nil {
		t.Fatal(e)
	}
	var next string
	for _, p := range status(c).Projects {
		if p.Name == "second" {
			next = p.ID
		}
	}
	if _, e = c.call("projects", &Action{Name: "temporary"}); e != nil {
		t.Fatal(e)
	}
	var temp string
	for _, p := range status(c).Projects {
		if p.Name == "temporary" {
			temp = p.ID
		}
	}
	if e = h.decide(temp, true); e != nil {
		t.Fatal(e)
	}
	disk := filepath.Join(dir, "projects", temp, "project.qcow2")
	chat := filepath.Join(dir, "chats", temp+".json")
	picture := filepath.Join(dir, "chats", temp+".images", "chat", "image")
	for _, file := range []string{disk, chat, picture} {
		if e = os.MkdirAll(filepath.Dir(file), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(file, []byte("content"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, action := range []string{"projects/rename", "projects/delete"} {
		if _, e = other.call(action, &Action{Project: temp, Name: "temporary"}); e == nil {
			t.Fatal("foreign edit", action)
		}
	}
	for _, name := range []string{"second", "../invalid", ""} {
		if _, e = c.call("projects/rename", &Action{Project: temp, Name: name}); e == nil {
			t.Fatal("invalid rename", name)
		}
	}
	if _, e = c.call("projects/rename", &Action{Project: temp, Name: "renamed"}); e != nil {
		t.Fatal(e)
	}
	if _, e = c.call("projects/delete", &Action{Project: temp, Name: "temporary"}); e == nil {
		t.Fatal("stale deletion")
	}
	for _, file := range []string{disk, chat, picture} {
		if _, e = os.Stat(file); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = c.call("projects/delete", &Action{Project: temp, Name: "renamed"}); e != nil {
		t.Fatal(e)
	}
	for _, file := range []string{disk, chat, picture} {
		if _, e = os.Stat(file); !os.IsNotExist(e) {
			t.Fatal("data left", file, e)
		}
	}
	for _, p := range status(c).Projects {
		if p.ID == temp {
			t.Fatal("project still visible")
		}
	}
	if e = h.decide(next, true); e != nil {
		t.Fatal(e)
	}
	ws, code = dial(c, next)
	if code != 101 {
		t.Fatal(code)
	}
	h.shutdown()
	ws.CloseNow()
	if _, code = dial(c, next); code != 403 {
		t.Fatal("shutting down receiver accepted new work")
	}
	if e = h.decide(c.id, false); e != nil {
		t.Fatal(e)
	}
	reopened, e := openHub(dir, vm)
	if e != nil || reopened.state.Devices[c.id].State != "revoked" || reopened.state.Projects[next].State != "revoked" {
		t.Fatal("revocation was not durable", e)
	}
	wrong, _, _ := identity(t.TempDir())
	bad := &Client{c.cfg, &http.Client{Transport: &http.Transport{TLSClientConfig: pinned(wrong, strings.Repeat("0", 64))}}, ""}
	if _, e = bad.call("status", nil); e == nil {
		t.Fatal("wrong receiver fingerprint accepted")
	}
}
func TestTerminalFilter(t *testing.T) {
	f := screenFilter{}
	input := []byte("cat🐈\x1b[35m!\x1b[0m\x1b]52;c;Zm9v\x07ok\x1bPdiscard\x1b\\\x1b[6n\x1b[?25l\x1b[5000t")
	var out bytes.Buffer
	for _, b := range input {
		out.Write(f.write([]byte{b}))
	}
	if want := "cat🐈\x1b[35m!\x1b[0mok\x1b[?25l"; out.String() != want {
		t.Fatalf("output %q", out.String())
	}
}
func TestWireGuardProfiles(t *testing.T) {
	dir := t.TempDir()
	if e := hostWire(dir, "", ""); e != nil {
		t.Fatal(e)
	}
	k, e := wgKey(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e = hostWire(dir, "10.77.0.2", k.Public); e != nil {
		t.Fatal(e)
	}
	if e = hostWire(dir, "10.77.0.3", k.Public); e == nil {
		t.Fatal("duplicate key")
	}
	path := filepath.Join(dir, "nyanex.conf")
	info, e := os.Stat(path)
	if e != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private profile permissions")
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "AllowedIPs = 10.77.0.2/32") || strings.Contains(string(b), k.Private) {
		t.Fatal("incorrect peer configuration")
	}
	for _, s := range []string{"host:51820\nPostUp=oops", ":10", "host:65536", "1.2.3.4"} {
		if endpoint(s) {
			t.Fatal(s)
		}
	}
}
