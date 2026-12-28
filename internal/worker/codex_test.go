package worker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexGateway(t *testing.T) {
	calls := 0
	code := 200
	h := VM{}.inference("ephemeral", func() (string, error) { return "receiver-only", nil }, &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://api.openai.com/v1/responses" || r.Header.Get("Authorization") != "Bearer receiver-only" || r.Header.Get("Cookie") != "" || r.Header.Get("OpenAI-Project") != "" {
			t.Fatal("bad destination or headers")
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["store"] != false || body["stream"] != true || body["client_metadata"] != nil {
			t.Fatal("unexpected body")
		}
		data := "data: success\n\n"
		if code != 200 {
			data = "private receiver-only error"
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Set-Cookie": {"private"}}, Body: io.NopCloser(strings.NewReader(data))}, nil
	})})
	const valid = `{"store":false,"stream":true,"model":"test","client_metadata":{"x":"y"},"input":[{"type":"additional_tools","tools":[{"type":"namespace","tools":[{"type":"function"}]}]},{"type":"message","role":"user","content":"hello"}]}`
	check := func(method, path, token, data string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(data))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Cookie", "secret")
		r.Header.Set("OpenAI-Project", "private")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), "receiver-only") || w.Header().Get("Set-Cookie") != "" || (want == 200 && !strings.Contains(w.Body.String(), "success")) {
			t.Fatalf("%s %s got %d, expected %d", method, path, w.Code, want)
		}
	}
	for _, path := range []string{"/v1/responses?extra", "/v1/messages", "/v1/projects", "/v1/files", "/v1/responses/previous", "/backend-api/codex/tasks", "/auth/login", "/v1/models"} {
		check("POST", path, "ephemeral", valid, 404)
	}
	const route = "/v1/responses"
	check("GET", route, "ephemeral", valid, 404)
	check("POST", route, "stale", valid, 403)
	for _, bad := range []string{valid + "{}", strings.Replace(valid, "false", "true", 1), strings.Replace(valid, "function", "mcp", 1), strings.Replace(valid, "message", "item_reference", 1), `{"store":false,"stream":true,"input":[],"conversation":"x"}`, `{"store":false,"stream":true,"input":[],"previous_response_id":"x"}`, `{"store":false,"stream":true,"input":[],"tools":[{"type":"file_search"}]}`} {
		check("POST", route, "ephemeral", bad, 400)
	}
	check("POST", route, "ephemeral", valid, 200)
	code = 401
	check("POST", route, "ephemeral", valid, 401)
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestCodexIsolation(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"CODEX_HOME", "OPENAI_API_KEY", "CODEX_ACCESS_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CODEX_THREAD_ID", "NYANEX_SESSION"} {
		t.Setenv(k, "host-secret")
	}
	vm := VM{Dir: t.TempDir()}
	if vm.Name() != "Codex" || (VM{CodexAccess: func() (string, error) { return "", nil }}).Name() != "Codex CLI" {
		t.Fatal("unexpected default")
	}
	if _, err := vm.access(); err == nil {
		t.Fatal("accepted ambient credentials")
	}
	archive := filepath.Join(vm.Dir, "codex-"+codexVersion+".tar.gz")
	if err := os.WriteFile(archive, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if installCodex(context.Background(), vm.Dir, archive) == nil {
		t.Fatal("unverified archive installed")
	}
	launch := func(port string) []string {
		t.Helper()
		cmd, err := guestCommand(context.Background(), request{Session: "guest-token"}, "http://127.0.0.1:"+port, "/tmp", home, "/work")
		if err != nil {
			t.Fatal(err)
		}
		env := strings.Join(cmd.Env, "\n")
		if cmd.Path != "/mnt/codex/bin/codex" || strings.Contains(env, "host-secret") || !strings.Contains(env, "CODEX_HOME="+home+"/.codex") || !strings.Contains(env, "NYANEX_SESSION=guest-token") {
			t.Fatal("unexpected guest environment")
		}
		data, err := os.ReadFile(filepath.Join(home, ".codex/config.toml"))
		if err != nil || !strings.Contains(string(data), "http://127.0.0.1:"+port+"/v1") || strings.Contains(string(data), "guest-token") {
			t.Fatal("invalid managed provider")
		}
		return cmd.Args[1:]
	}
	if len(launch("1234")) != 0 {
		t.Fatal("resumed empty project")
	}
	sessions := filepath.Join(home, ".codex/sessions/2026/12/01")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessions, "rollout-local.jsonl"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if strings.Join(launch("5678"), " ") != "resume --last" {
		t.Fatal("missing project resume")
	}
}
