package worker

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectShell(t *testing.T) {
	in, w := io.Pipe()
	out, r := io.Pipe()
	defer in.Close()
	defer out.Close()
	done := make(chan error, 1)
	go func() { done <- projectShell("http://localhost", json.NewDecoder(in), json.NewEncoder(r)) }()
	enc := json.NewEncoder(w)
	dec := json.NewDecoder(out)
	if err := enc.Encode(Input{Data: []byte("echo hello; echo world >&2; exit 3")}); err != nil {
		t.Fatal(err)
	}
	var e Event
	if err := dec.Decode(&e); err != nil || e.Kind != "shell" || !strings.Contains(e.Text, "exit status 3\nhello\nworld") {
		t.Fatal(e, err)
	}
	tmp, err := os.MkdirTemp("/tmp", "nyanex-guest-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "test image.png")
	data := bytes.Repeat([]byte("image"), 32768)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := enc.Encode(Input{ImagePath: path}); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&e); err != nil || e.Kind != "image" || e.Text != base64.StdEncoding.EncodeToString(data) {
		t.Fatal("guest image transfer", err, e.Kind)
	}
	if (Input{ImagePath: path}).Valid() {
		t.Fatal("legacy terminal accepted image path")
	}
	for _, path := range []string{"/etc/hosts", "/tmp/../etc/hosts", filepath.Dir(path)} {
		if _, err := readGuestImage(path); err == nil {
			t.Fatal("invalid path", path)
		}
	}
	enc.Encode(Input{Stop: true})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var b limitedOutput
	if n, _ := b.Write(bytes.Repeat([]byte("x"), 100000)); n != 100000 || !b.truncated || b.Len() != 32768 {
		t.Fatal("output cap")
	}
}
