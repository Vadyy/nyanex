package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestLegacyMediaUpgrade(t *testing.T) {
	if _, err := exec.LookPath("xorriso"); err != nil {
		t.Skip("requires xorriso")
	}
	dir := t.TempDir()
	vm := VM{Dir: dir, Claude: true}
	for _, d := range []string{"image", "projects/existing"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("claude", "test cli")
	write("gh-"+ghVersion, "test GitHub CLI")
	write("image/base.qcow2", "base")
	write("image/seed.iso", "old unstamped media")
	write("projects/existing/project.qcow2", "existing project contents")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	updates := 0
	check := func(want int) {
		t.Helper()
		if err := vm.updateSeed(context.Background(), false, func() { updates++ }); err != nil {
			t.Fatal(err)
		}
		if updates != want {
			t.Fatalf("got %d rebuilds, want %d", updates, want)
		}
	}
	check(1)
	check(1)
	write("claude", "updated cli")
	check(2)
	b, err := os.ReadFile(filepath.Join(dir, "projects/existing/project.qcow2"))
	if err != nil || string(b) != "existing project contents" {
		t.Fatal("project disk changed", err)
	}
}
