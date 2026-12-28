package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"nyanex/internal/worker"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImageBoundary(t *testing.T) {
	data, err := os.ReadFile("rofi-cat.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, imgs := range [][][]byte{{{}}, {data, data, data, data, data}, {make([]byte, worker.MaxImageBytes+1)}} {
		b, _ := json.Marshal(object{"kind": "send", "images": imgs})
		if _, ok := parseChat(b); ok {
			t.Fatal("unexpected image batch accepted")
		}
	}
	dir := chatImages(t.TempDir())
	if _, _, err := dir.attach("test", [][]byte{data, []byte("file:///tmp/no.png")}); err == nil {
		t.Fatal("accepted non-image")
	}
	if files, err := os.ReadDir(filepath.Join(string(dir), "test")); err != nil || len(files) != 0 {
		t.Fatal("partial upload retained")
	}
	ids, urls, err := dir.attach("test", [][]byte{data})
	if err != nil || len(ids) != 1 || !strings.HasPrefix(urls[0], "data:image/png;base64,") {
		t.Fatal(err)
	}
	var out bytes.Buffer
	a := appServer{enc: json.NewEncoder(&out)}
	a.answer(5, "exit 0\nViewed image", urls...)
	var reply struct {
		Result struct {
			Success      bool
			ContentItems []struct{ Type, ImageURL string }
		}
	}
	if json.Unmarshal(out.Bytes(), &reply) != nil || !reply.Result.Success || len(reply.Result.ContentItems) != 2 {
		t.Fatal("missing image tool output")
	}
	if item := reply.Result.ContentItems[1]; item.Type != "inputImage" || item.ImageURL != urls[0] {
		t.Fatal("wrong tool image")
	}
	if got, err := decodeGeneratedImage(urls[0]); err != nil || !bytes.Equal(got, data) {
		t.Fatal("data URL roundtrip")
	}
	if got, err := decodeGeneratedImage(base64.StdEncoding.EncodeToString(data)); err != nil || !bytes.Equal(got, data) {
		t.Fatal("base64 roundtrip")
	}
	c := conversation{Messages: []message{{Role: "user", Text: "photo", Images: ids}}}
	if strings.Contains(c.resumePrompt("more"), ids[0]) {
		t.Fatal("image ID leaked to replay")
	}
}
