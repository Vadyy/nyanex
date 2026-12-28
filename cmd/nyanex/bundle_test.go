package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopPayload(t *testing.T) {
	archive := func(names ...string) []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		for _, name := range names {
			file, err := w.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = file.Write([]byte("payload")); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	dir := t.TempDir()
	if err := unpackDesktop(dir, archive(loaderName, "nyanex-gui", "xkb/rules/evdev")); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{loaderName: 0700, "nyanex-gui": 0700, "xkb/rules/evdev": 0600} {
		f, err := os.Stat(filepath.Join(dir, name))
		if err != nil || f.Mode().Perm() != mode {
			t.Fatal(name, err)
		}
	}
	for _, invalid := range [][]byte{archive("../outside"), archive("/outside"), archive("duplicate", "duplicate"), []byte("bad zip")} {
		if err := unpackDesktop(t.TempDir(), invalid); err == nil {
			t.Fatal("accepted invalid bundle")
		}
	}
}
