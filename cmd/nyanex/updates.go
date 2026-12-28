package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"debug/buildinfo"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Release builds set this via -ldflags. The marker also lets the publisher
// check the embedded version without executing an artifact for another CPU.
var buildTag = "nyanex.release/1/end"

func version() uint64 {
	v, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(buildTag, "nyanex.release/"), "/end"), 10, 64)
	return v
}

const maxRelease = 64 << 20

type release struct {
	Version          uint64
	OS, Arch, SHA256 string
	Size             int64
}
type signedRelease struct {
	Release        release
	Key, Signature []byte
}

func (r release) message() []byte {
	b, _ := json.Marshal(r)
	return append([]byte("nyanex/client-release/v1\x00"), b...)
}
func (s signedRelease) verify(pin, arch string) error {
	r := s.Release
	if len(s.Key) != ed25519.PublicKeySize || fingerprint(s.Key) != pin || !ed25519.Verify(s.Key, r.message(), s.Signature) {
		return errors.New("release signature does not match the pinned server")
	}
	if r.Version == 0 || r.OS != "linux" || r.Arch != arch || !releaseArch(arch) || r.Size < 1 || r.Size > maxRelease || decodePin(r.SHA256) != nil {
		return errors.New("invalid client release")
	}
	return nil
}
func releaseArch(s string) bool { return s == "amd64" || s == "arm64" }
func readLimited(r io.Reader, max int64) ([]byte, error) {
	b, e := io.ReadAll(io.LimitReader(r, max+1))
	if e == nil && int64(len(b)) > max {
		return nil, errors.New("update exceeds size limit")
	}
	return b, e
}

func publish(dir, v, path string) error {
	n, e := strconv.ParseUint(v, 10, 64)
	if e != nil || n == 0 || strconv.FormatUint(n, 10) != v {
		return errors.New("release number must be a positive integer")
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	b, e := readLimited(f, maxRelease)
	if e != nil {
		return e
	}
	info, e := buildinfo.Read(bytes.NewReader(b))
	if e != nil || info.Path != "nyanex/cmd/nyanex" {
		return errors.New("expected a Nyanex executable")
	}
	obj, e := elf.NewFile(bytes.NewReader(b))
	if e != nil {
		return e
	}
	arch := map[elf.Machine]string{elf.EM_X86_64: "amd64", elf.EM_AARCH64: "arm64"}[obj.Machine]
	if !releaseArch(arch) || !bytes.Contains(b, []byte("nyanex.release/"+v+"/end")) {
		return errors.New("unsupported architecture or missing matching release stamp")
	}
	unlock, e := lock(dir, "publish.lock")
	if e != nil {
		return e
	}
	defer unlock()
	files := filepath.Join(dir, "releases")
	if e = os.MkdirAll(files, 0700); e != nil {
		return e
	}
	index := filepath.Join(files, arch+".json")
	var old signedRelease
	if e = load(index, &old); e == nil && n <= old.Release.Version {
		return errors.New("use a higher release number")
	} else if e != nil && !os.IsNotExist(e) {
		return e
	}
	cert, _, e := identity(dir)
	if e != nil {
		return e
	}
	r := release{n, "linux", arch, fingerprint(b), int64(len(b))}
	key := cert.PrivateKey.(ed25519.PrivateKey)
	s := signedRelease{r, key.Public().(ed25519.PublicKey), ed25519.Sign(key, r.message())}
	if e = writePrivate(filepath.Join(files, r.SHA256), b); e != nil {
		return e
	}
	return save(index, s)
}

func (h *Hub) serveUpdate(w http.ResponseWriter, r *http.Request, id string) {
	h.mu.Lock()
	allowed := h.state.Devices[id].State == "approved"
	h.mu.Unlock()
	if !allowed {
		http.Error(w, "device approval required", 403)
		return
	}
	arch := r.URL.Query().Get("arch")
	if !releaseArch(arch) {
		http.NotFound(w, r)
		return
	}
	var s signedRelease
	dir := filepath.Join(h.dir, "releases")
	e := load(filepath.Join(dir, arch+".json"), &s)
	if os.IsNotExist(e) {
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, "release unavailable", 500)
		return
	}
	if r.URL.Path == "/v1/update" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s)
		return
	}
	if r.URL.Query().Get("sha") != s.Release.SHA256 || decodePin(s.Release.SHA256) != nil {
		http.NotFound(w, r)
		return
	}
	// A separate deadline allows a large release over a slow relayed connection.
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
	http.ServeFile(w, r, filepath.Join(dir, s.Release.SHA256))
}

type stagedRelease struct {
	s       signedRelease
	path    string
	managed bool
}
type updateCheck struct {
	ready *stagedRelease
	err   error
}

func (c *Client) checkUpdate(ctx context.Context, dir string) (*stagedRelease, error) {
	hc := *c.http
	hc.Timeout = 5 * time.Minute
	get := func(path string) (*http.Response, error) {
		req, e := http.NewRequestWithContext(ctx, "GET", "https://"+c.cfg.Address+path, nil)
		if e != nil {
			return nil, e
		}
		return hc.Do(req)
	}
	arch := runtime.GOARCH
	resp, e := get("/v1/update?arch=" + arch + "&version=" + strconv.FormatUint(version(), 10))
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, nil
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("release check returned HTTP %d", resp.StatusCode)
	}
	var s signedRelease
	b, e := readLimited(resp.Body, 4096)
	if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(b, &s); e != nil {
		return nil, e
	}
	if e = s.verify(c.cfg.Pin, arch); e != nil {
		return nil, e
	}
	r := s.Release
	if r.Version <= version() {
		return nil, nil
	}
	self, e := os.Executable()
	if e != nil {
		return nil, e
	}
	stage := &stagedRelease{s: s, path: filepath.Join(dir, "update-"+r.SHA256), managed: strings.HasPrefix(self, "/nix/store/")}
	if stage.managed {
		return stage, nil
	}
	if _, e = stage.payload(); e == nil {
		return stage, nil
	}
	resp, e = get("/v1/update/file?arch=" + arch + "&sha=" + r.SHA256)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}
	b, e = readLimited(resp.Body, r.Size)
	if e != nil {
		return nil, e
	}
	if int64(len(b)) != r.Size || fingerprint(b) != r.SHA256 {
		return nil, errors.New("download checksum mismatch")
	}
	if e = writePrivate(stage.path, b); e != nil {
		return nil, e
	}
	return stage, nil
}
func (s stagedRelease) payload() ([]byte, error) {
	f, e := os.Open(s.path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := readLimited(f, s.s.Release.Size)
	if e != nil {
		return nil, e
	}
	if int64(len(b)) != s.s.Release.Size || fingerprint(b) != s.s.Release.SHA256 {
		return nil, errors.New("staged update checksum mismatch")
	}
	return b, nil
}
func (s stagedRelease) activate(target, pin string) error {
	if strings.HasPrefix(target, "/nix/store/") {
		return errors.New("update this Nix-managed installation with Nix")
	}
	if e := s.s.verify(pin, runtime.GOARCH); e != nil {
		return e
	}
	if s.s.Release.Version <= version() {
		return errors.New("release is not newer")
	}
	data, e := s.payload()
	if e != nil {
		return e
	}
	// Stage beside the executable so rename is atomic across config/install mounts.
	dir := filepath.Dir(target)
	tmp, e := os.MkdirTemp(dir, ".nyanex-update-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	next := filepath.Join(tmp, "next")
	if e = os.WriteFile(next, data, 0755); e != nil {
		return e
	}
	prev := filepath.Join(tmp, "previous")
	if e = os.Link(target, prev); e != nil {
		return e
	}
	if e = os.Rename(prev, target+".previous"); e != nil {
		return e
	}
	return os.Rename(next, target)
}
func installAndRestart(stage stagedRelease, c *Client, dir string) error {
	unlock, e := lock(dir, "update.lock")
	if e != nil {
		return e
	}
	defer unlock()
	self, e := os.Executable()
	if e != nil {
		return e
	}
	running, e := os.Stat("/proc/self/exe")
	if e != nil {
		return e
	}
	installed, e := os.Stat(self)
	if e != nil || !os.SameFile(running, installed) {
		return errors.New("executable changed. Relaunch nyanex")
	}
	if e = stage.activate(self, c.cfg.Pin); e != nil {
		return e
	}
	os.Remove(stage.path)
	if e = syscall.Exec(self, []string{self}, os.Environ()); e != nil {
		if restore := os.Rename(self+".previous", self); restore != nil {
			return fmt.Errorf("restart failed: %v; restore failed: %w", e, restore)
		}
		return e
	}
	return nil
}
