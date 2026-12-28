package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
)

// Pin the entire official package, including its matching Linux sandbox helper.
// Never resolve codex through PATH or inspect the receiver's Codex installation.
const codexVersion = "0.180.0"
const codexSHA = "2cb8bcc392ab7d5a18e767bbd7350fbd88d499ada25d6ba7baaf33dc10b70cb2"
const codexURL = "https://github.com/openai/codex/releases/download/rust-v" + codexVersion + "/codex-package-x86_64-unknown-linux-musl.tar.gz"

func (v VM) tool(ctx context.Context) (string, error) {
	if v.Claude {
		return exec.LookPath("claude")
	}
	path := filepath.Join(v.Dir, "codex-"+codexVersion+".tar.gz")
	if _, err := os.Stat(path); err == nil {
		return path, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	tmp, err := os.CreateTemp(v.Dir, ".codex-package-")
	if err != nil {
		return "", err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	cmd := exec.CommandContext(ctx, "curl", "-q", "--proto", "=https", "-fsSL", "--retry", "2", codexURL, "-o", tmp.Name())
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("download worker Codex CLI: %w", err)
	}
	if err := verifyCodex(tmp.Name()); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}

func verifyCodex(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != codexSHA {
		return errors.New("worker Codex package checksum mismatch")
	}
	return nil
}

func installCodex(ctx context.Context, src, archive string) error {
	if err := verifyCodex(archive); err != nil {
		return err
	}
	dir := filepath.Join(src, "codex")
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "tar", "-xzf", archive, "-C", dir, "bin/codex", "bin/codex-exec-server", "bin/codex-code-mode-host", "codex-package.json", "codex-path/rg", "codex-resources/bwrap")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("unpack worker Codex CLI: %w %s", err, out)
	}
	return nil
}

// The gateway is the trust boundary. A modified project can make arbitrary
// HTTP requests, but cannot select an account, destination or stored context.
func codexRequest(r *http.Request) (*http.Request, error) {
	var body map[string]any
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	bad := errors.New("expected a stateless Codex request")
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || body["store"] != false || body["stream"] != true {
		return nil, bad
	}
	input, ok := body["input"].([]any)
	if !ok {
		return nil, bad
	}
	for _, item := range input {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, bad
		}
		switch obj["type"] {
		case "additional_tools":
			if !localTools(obj["tools"]) {
				return nil, bad
			}
		case "message", "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output", "reasoning", "compaction":
		default:
			return nil, bad
		}
	}
	if tools, ok := body["tools"]; ok && !localTools(tools) {
		return nil, bad
	}
	for k := range body {
		switch k {
		case "stream", "store", "model", "input", "instructions", "tools", "tool_choice", "parallel_tool_calls", "reasoning", "include", "text", "service_tier":
		case "prompt_cache_key", "client_metadata":
			delete(body, k)
		default:
			return nil, bad
		}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", "https://api.openai.com/v1/responses", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "Nyanex")
	return req, nil
}

func localTools(value any) bool {
	tools, ok := value.([]any)
	if !ok {
		return false
	}
	for _, tool := range tools {
		t, ok := tool.(map[string]any)
		if !ok {
			return false
		}
		switch t["type"] {
		case "namespace":
			if !localTools(t["tools"]) {
				return false
			}
		case "function", "custom":
		default:
			return false
		}
	}
	return true
}
