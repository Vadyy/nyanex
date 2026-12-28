package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Lucide cat, matching the GPUI asset with the Mocha mauve stroke.
//
//go:embed rofi-cat.png
var rofiIcon string

// Rofi is normally short-lived. Check for its executable, never start it.
// Registration is optional. A read-only profile must still launch the GUI.
func registerRofi(self string) {
	if os.Geteuid() == 0 || os.Getenv("NYANEX_NO_ROFI") == "1" || strings.HasPrefix(self, "/nix/store/") || strings.HasSuffix(self, ".previous") {
		return
	}
	if _, err := exec.LookPath("rofi"); err != nil {
		if _, err = exec.LookPath("rofi-wayland"); err != nil {
			return
		}
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		data = filepath.Join(home, ".local", "share")
	}
	// Use a quoted literal Exec argument. Skip paths needing shell-like
	// escaping or desktop field-code expansion rather than guessing.
	for _, path := range []string{data, self} {
		if !filepath.IsAbs(path) || !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 || strings.ContainsAny(path, "\\\"$`%") {
			return
		}
	}
	entry := filepath.Join(data, "applications", "nyanex.desktop")
	if _, err := os.Lstat(entry); !os.IsNotExist(err) {
		return
	}
	icon := filepath.Join(data, "nyanex", "rofi-cat.png")
	if !addLauncherFile(icon, rofiIcon) {
		return
	}
	addLauncherFile(entry, fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Nyanex
Exec="%s"
Icon=%s
Terminal=false
Categories=Development;
`, self, icon))
}

// Publish complete files without replacing anything (including symlinks).
// A matching icon can be reused if the user removed the desktop entry.
func addLauncherFile(path, content string) bool {
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0755) != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".nyanex-*")
	if err != nil {
		return false
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(content)
	if f.Close() != nil || err != nil {
		return false
	}
	if err = os.Link(f.Name(), path); err == nil {
		return true
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(content)) {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && string(b) == content
}
