package worker

import (
	"bytes"
	"encoding/json"
	"io"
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
	enc.Encode(Input{Stop: true})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var b limitedOutput
	if n, _ := b.Write(bytes.Repeat([]byte("x"), 100000)); n != 100000 || !b.truncated || b.Len() != 32768 {
		t.Fatal("output cap")
	}
}
