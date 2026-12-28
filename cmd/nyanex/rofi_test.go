package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRofiRegistration(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("registration disabled for root")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("NYANEX_NO_ROFI", "")
	app := filepath.Join(dir, "Apps with spaces", "nyanex4")
	data := filepath.Join(dir, ".local", "share")
	entry := filepath.Join(data, "applications", "nyanex.desktop")
	absent := func() {
		t.Helper()
		if _, err := os.Lstat(data); !os.IsNotExist(err) {
			t.Fatal("unexpected registration", err)
		}
	}
	registerRofi(app)
	absent()
	if err := os.WriteFile(filepath.Join(dir, "rofi-wayland"), []byte("unused"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{app + ".previous", "/nix/store/abc/nyanex", app + "%u", app + "\nExec=bad", app + "\"", "relative"} {
		registerRofi(path)
		absent()
	}
	t.Setenv("NYANEX_NO_ROFI", "1")
	registerRofi(app)
	absent()
	t.Setenv("NYANEX_NO_ROFI", "")
	registerRofi(app)
	b, err := os.ReadFile(entry)
	if err != nil || !strings.Contains(string(b), "Exec=\""+app+"\"\n") {
		t.Fatal(string(b), err)
	}
	icon := filepath.Join(data, "nyanex", "rofi-cat.png")
	if b, err = os.ReadFile(icon); err != nil || string(b) != rofiIcon {
		t.Fatal("missing icon", err)
	}
	if err = os.WriteFile(entry, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	registerRofi(app)
	if b, err = os.ReadFile(entry); err != nil || string(b) != "custom" {
		t.Fatal("changed custom entry")
	}
	target := filepath.Join(dir, "unrelated")
	if err = os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if addLauncherFile(filepath.Join(dir, "link"), "content") {
		t.Fatal("replaced symlink")
	}
	if _, err = os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("followed symlink")
	}
}
