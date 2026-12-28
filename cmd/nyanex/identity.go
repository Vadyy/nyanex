package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

func configDir(role string) (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "nyanex", role)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func writePrivate(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".nyanex-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func save(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(path, b)
}

func load(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func fingerprint(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

func identity(dir string) (tls.Certificate, string, error) {
	path := filepath.Join(dir, "identity")
	seed, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		seed = make([]byte, ed25519.SeedSize)
		if _, err = rand.Read(seed); err != nil {
			return tls.Certificate{}, "", err
		}
		// Publish a complete seed exactly once, even during simultaneous first starts.
		tmp, e := os.CreateTemp(dir, ".identity-")
		if e != nil {
			return tls.Certificate{}, "", e
		}
		defer os.Remove(tmp.Name())
		_, e = tmp.Write(seed)
		ce := tmp.Close()
		if e != nil {
			return tls.Certificate{}, "", e
		}
		if ce != nil {
			return tls.Certificate{}, "", ce
		}
		if e = os.Link(tmp.Name(), path); errors.Is(e, os.ErrExist) {
			seed, err = os.ReadFile(path)
		} else {
			err = e
		}
	}
	if err != nil {
		return tls.Certificate{}, "", err
	}
	if len(seed) != ed25519.SeedSize {
		return tls.Certificate{}, "", errors.New("invalid device identity")
	}
	key := ed25519.NewKeyFromSeed(seed)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, fingerprint(key.Public().(ed25519.PublicKey)), nil
}

func peerID(c *x509.Certificate) string {
	k, ok := c.PublicKey.(ed25519.PublicKey)
	if !ok {
		return ""
	}
	return fingerprint(k)
}

func pinned(cert tls.Certificate, pin string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, InsecureSkipVerify: true, // Trust the operator-verified Ed25519 public key.
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) != 1 || peerID(s.PeerCertificates[0]) != pin {
				return errors.New("receiver fingerprint mismatch. Compare with nyanex init on the host")
			}
			return nil
		}}
}

// Every piece of remote text passes through this before rendering in a terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
}

func validName(s string) bool {
	if s == "" || len(s) > 64 || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" ._-", r)) {
			return false
		}
	}
	return true
}

func newID() string { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func decodePin(s string) error {
	b, e := hex.DecodeString(s)
	if e != nil || len(b) != 32 || s != strings.ToLower(s) {
		return fmt.Errorf("expected a 64-character lowercase fingerprint")
	}
	return nil
}
