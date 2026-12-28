package main

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStandaloneUpdate(t *testing.T) {
	dir := t.TempDir()
	stageDir := t.TempDir()
	h, e := openHub(dir, nil)
	if e != nil {
		t.Fatal(e)
	}
	cert, pin, e := identity(dir)
	if e != nil {
		t.Fatal(e)
	}
	device, id, e := identity(stageDir)
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewUnstartedServer(h)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert}
	server.StartTLS()
	defer server.Close()
	c := Client{cfg: ClientConfig{Address: strings.TrimPrefix(server.URL, "https://"), Pin: pin}, http: &http.Client{Transport: &http.Transport{TLSClientConfig: pinned(device, pin)}}}
	check := func() (*stagedRelease, error) { return c.checkUpdate(context.Background(), stageDir) }
	if _, e = check(); e == nil {
		t.Fatal("unenrolled device accepted")
	}
	h.mu.Lock()
	h.state.Devices[id] = Device{State: "approved"}
	h.mu.Unlock()
	if s, e := check(); e != nil || s != nil {
		t.Fatal("empty release registry", s, e)
	}
	files := filepath.Join(dir, "releases")
	if e = os.Mkdir(files, 0700); e != nil {
		t.Fatal(e)
	}
	data := []byte("standalone fixture")
	r := release{version() + 1, "linux", runtime.GOARCH, fingerprint(data), int64(len(data))}
	key := cert.PrivateKey.(ed25519.PrivateKey)
	manifest := signedRelease{r, key.Public().(ed25519.PublicKey), ed25519.Sign(key, r.message())}
	index := filepath.Join(files, r.Arch+".json")
	blob := filepath.Join(files, r.SHA256)
	if e = save(index, manifest); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(blob, []byte("truncated"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = check(); e == nil {
		t.Fatal("bad download accepted")
	}
	if e = os.WriteFile(blob, data, 0600); e != nil {
		t.Fatal(e)
	}
	stage, e := check()
	if e != nil || stage == nil {
		t.Fatal("stage", e)
	}
	target := filepath.Join(t.TempDir(), "nyanex")
	if e = os.WriteFile(target, []byte("previous"), 0755); e != nil {
		t.Fatal(e)
	}
	if e = stage.activate(target, strings.Repeat("0", 64)); e == nil {
		t.Fatal("wrong signer accepted")
	}
	if e = os.WriteFile(stage.path, []byte("tampered"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = stage.activate(target, pin); e == nil {
		t.Fatal("staged tampering accepted")
	}
	stage, e = check()
	if e != nil {
		t.Fatal(e)
	}
	if e = stage.activate(target, pin); e != nil {
		t.Fatal(e)
	}
	for p, want := range map[string]string{target: string(data), target + ".previous": "previous"} {
		b, e := os.ReadFile(p)
		if e != nil || string(b) != want {
			t.Fatal("installation mismatch", p, e)
		}
	}
	manifest.Release.Version++
	if e = save(index, manifest); e != nil {
		t.Fatal(e)
	}
	if _, e = check(); e == nil {
		t.Fatal("forged manifest accepted")
	}
}

func TestDesktopUpdateNotification(t *testing.T) {
	dir := t.TempDir()
	bundle := t.TempDir()
	t.Setenv("NYANEX_BUNDLE_DIR", bundle)
	h, err := openHub(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	cert, pin, err := identity(dir)
	if err != nil {
		t.Fatal(err)
	}
	clientDir := t.TempDir()
	device, id, err := identity(clientDir)
	if err != nil {
		t.Fatal(err)
	}
	h.state.Devices[id] = Device{State: "approved"}
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert}
	srv.StartTLS()
	defer srv.Close()
	c := Client{cfg: ClientConfig{Address: strings.TrimPrefix(srv.URL, "https://"), Pin: pin}, http: &http.Client{Transport: &http.Transport{TLSClientConfig: pinned(device, pin)}}}
	data := []byte("test desktop build")
	r := release{version() + 1, "linux", runtime.GOARCH, fingerprint(data), int64(len(data))}
	key := cert.PrivateKey.(ed25519.PrivateKey)
	signed := signedRelease{r, key.Public().(ed25519.PublicKey), ed25519.Sign(key, r.message())}
	files := filepath.Join(dir, "releases")
	if err = os.Mkdir(files, 0700); err != nil {
		t.Fatal(err)
	}
	if err = save(filepath.Join(files, r.Arch+".json"), signed); err != nil {
		t.Fatal(err)
	}
	if err = writePrivate(filepath.Join(files, r.SHA256), data); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	notified := false
	c.watchDesktopUpdates(ctx, clientDir, func(v any) error {
		event := v.(object)
		if event["kind"] != "desktopUpdate" || event["version"] != r.Version {
			t.Fatal(v)
		}
		var saved signedRelease
		if err := load(filepath.Join(bundle, "update.json"), &saved); err != nil || saved.verify(pin, r.Arch) != nil {
			t.Fatal("manifest unavailable")
		}
		stage := stagedRelease{s: saved, path: filepath.Join(clientDir, "update-"+r.SHA256)}
		if _, err := stage.payload(); err != nil {
			t.Fatal(err)
		}
		notified = true
		return nil
	})
	if !notified {
		t.Fatal("no update notification")
	}
}
