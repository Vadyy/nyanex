package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var desktopBundle []byte

const loaderName = "ld-linux-x86-64.so.2"

// Only unpack the embedded payload from the signed executable. Never
// execute a downloaded archive or reuse an unverified cache directory.
func unpackDesktop(dir string, data []byte) error {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	left := int64(256 << 20)
	for _, f := range z.File {
		if !filepath.IsLocal(f.Name) || !f.Mode().IsRegular() {
			return errors.New("invalid desktop payload entry")
		}
		path := filepath.Join(dir, f.Name)
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		mode := os.FileMode(0600)
		if f.Name == "nyanex-gui" || f.Name == loaderName {
			mode = 0700
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			src.Close()
			return err
		}
		n, err := io.Copy(out, io.LimitReader(src, left+1))
		src.Close()
		closeErr := out.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		left -= n
		if left < 0 {
			return errors.New("desktop payload too large")
		}
	}
	return nil
}

func runBundle(self string, data []byte) error {
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	base := filepath.Join(cache, "nyanex")
	if err = os.MkdirAll(base, 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(base, "desktop-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if strings.ContainsAny(dir, ":;") {
		return errors.New("desktop cache path contains library path separators")
	}
	if err = unpackDesktop(dir, data); err != nil {
		return fmt.Errorf("unpack desktop: %w", err)
	}
	if err = os.Symlink(self, filepath.Join(dir, "nyanex")); err != nil {
		return err
	}
	// Explicitly invoke the matching loader. NixOS doesn't provide a
	// conventional /lib64 interpreter. Keep library paths local to GPUI.
	libs := dir
	const drivers = "/run/opengl-driver"
	if _, err := os.Stat(drivers); err == nil {
		libs += ":" + drivers + "/lib"
	}
	cmd := exec.Command(filepath.Join(dir, loaderName), "--inhibit-cache", "--library-path", libs, filepath.Join(dir, "nyanex-gui"))
	cmd.Env = append(os.Environ(), "NYANEX_BUNDLE_DIR="+dir, "XKB_CONFIG_ROOT="+filepath.Join(dir, "xkb"))
	if _, err := os.Stat(drivers + "/share/vulkan/icd.d"); err == nil && os.Getenv("VK_DRIVER_FILES") == "" && os.Getenv("VK_ICD_FILENAMES") == "" {
		cmd.Env = append(cmd.Env, "VK_ADD_DRIVER_FILES="+drivers+"/share/vulkan/icd.d")
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	registerRofi(self)
	if err = cmd.Run(); err != nil {
		// Only the desktop's explicit restart action returns this exit code.
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 75 {
			var manifest signedRelease
			if err = load(filepath.Join(dir, "update.json"), &manifest); err != nil {
				return err
			}
			clientDir, err := configDir("client")
			if err != nil {
				return err
			}
			c, err := client(clientDir)
			if err != nil {
				return err
			}
			if err = manifest.verify(c.cfg.Pin, runtime.GOARCH); err != nil {
				return err
			}
			stage := stagedRelease{s: manifest, path: filepath.Join(clientDir, "update-"+manifest.Release.SHA256)}
			// A successful exec replaces this process without running defers.
			os.RemoveAll(dir)
			return installAndRestart(stage, c, clientDir)
		}
		return fmt.Errorf("desktop launch failed: %w (check Vulkan and the display, or run nyanex connect)", err)
	}
	return nil
}

// Keep downloads off the status and chat loops. The launcher re-verifies
// the signed manifest and staged bytes before replacing its own executable.
func (c *Client) watchDesktopUpdates(ctx context.Context, dir string, emit func(any) error) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		stage, err := c.checkUpdate(ctx, dir)
		if err == nil && stage != nil {
			if !stage.managed {
				err = save(filepath.Join(os.Getenv("NYANEX_BUNDLE_DIR"), "update.json"), stage.s)
			}
			if err == nil {
				emit(object{"kind": "desktopUpdate", "version": stage.s.Release.Version, "managed": stage.managed})
				return
			}
		}
		if err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "Nyanex update check:", clean(err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
