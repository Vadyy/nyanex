package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"nyanex/internal/worker"
)

func TestDesktopBoundary(t *testing.T) {
	for _, invalid := range []string{
		`{"kind":"thread/list"}`, `{"kind":"send","text":"x","threadId":"foreign"}`,
		`{"kind":"send","text":"x","cwd":"/"}`, `{"kind":"send","text":"x","tools":[]}`,
		`{"kind":"send","text":"x"}{}`, `{"kind":"send","text":"  "}`,
	} {
		if _, ok := parseChat([]byte(invalid)); ok {
			t.Fatal(invalid)
		}
	}
	got := (conversation{Messages: []message{{Role: "command", Text: "private-tool"}, {Role: "user", Text: "previous prompt"}, {Role: "assistant", Text: "previous reply"}}}).resumePrompt("next")
	if strings.Contains(got, "private-tool") || !strings.Contains(got, "previous reply") || !strings.HasSuffix(got, "next") {
		t.Fatal(got)
	}
}

// Invoked as an app-server stand-in by TestDesktopSession. Simulate unrelated
// notifications and private metadata even on responses we do need.
func TestFakeCodex(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "fake-app" {
		t.Skip()
	}
	enc := json.NewEncoder(os.Stdout)
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(nil, maxChatFrame)
	for scan.Scan() {
		var r struct {
			ID     any
			Method string
			Params struct {
				Ephemeral, IsolatedDynamicTools bool
				ThreadID, Effort                string
				Input                           []struct{ Type, URL string }
				DynamicTools                    []struct{ Name string }
			}
			Result struct{ Success bool }
		}
		if json.Unmarshal(scan.Bytes(), &r) != nil {
			os.Exit(2)
		}
		respond := func(o object) { enc.Encode(object{"id": r.ID, "result": o}) }
		switch r.Method {
		case "initialize":
			respond(object{"codexHome": "PRIVATE"})
		case "initialized":
		case "account/read":
			respond(object{"account": object{"type": "chatgpt", "email": "PRIVATE"}})
		case "model/list":
			respond(object{"data": []object{{"model": "demo", "displayName": "Demo", "defaultReasoningEffort": "high", "supportedReasoningEfforts": []object{{"reasoningEffort": "high", "description": "PRIVATE"}}}}})
		case "thread/start":
			if !r.Params.Ephemeral || !r.Params.IsolatedDynamicTools || len(r.Params.DynamicTools) != 2 || r.Params.DynamicTools[1].Name != "vm_view_image" {
				os.Exit(2)
			}
			respond(object{"thread": object{"id": "PRIVATE", "ephemeral": true, "path": nil}, "modelProvider": "openai", "isolatedDynamicTools": true})
		case "thread/compact/start":
			if r.Params.ThreadID != "PRIVATE" {
				os.Exit(2)
			}
			respond(object{})
			enc.Encode(object{"method": "turn/started", "params": object{"threadId": "PRIVATE", "turn": object{"id": "reduce"}}})
			compactEvents(enc, "reduce", 1200)
			enc.Encode(object{"method": "turn/completed", "params": object{"threadId": "PRIVATE", "turn": object{"id": "reduce", "status": "completed"}}})
		case "turn/start":
			if r.Params.ThreadID != "PRIVATE" || r.Params.Effort != "high" {
				os.Exit(2)
			}
			respond(object{"turn": object{"id": "turn"}})
			if r.Params.Input[0].Type == "image" {
				result, ok := strings.CutPrefix(r.Params.Input[0].URL, "data:image/png;base64,")
				if !ok {
					os.Exit(2)
				}
				enc.Encode(object{"method": "item/completed", "params": object{"threadId": "PRIVATE", "turnId": "turn", "item": object{"id": "generated", "type": "imageGeneration", "result": result, "savedPath": "PRIVATE"}}})
				enc.Encode(object{"id": 78, "method": "item/tool/call", "params": object{"threadId": "PRIVATE", "turnId": "turn", "tool": "vm_view_image", "arguments": object{"path": "/work/test.png"}}})
				continue
			}
			enc.Encode(object{"method": "item/agentMessage/delta", "params": object{"threadId": "other", "turnId": "turn", "delta": "PRIVATE"}})
			enc.Encode(object{"id": 77, "method": "item/tool/call", "params": object{"threadId": "PRIVATE", "turnId": "turn", "tool": "vm_shell", "arguments": object{"command": "pwd"}}})
		case "":
			if r.ID == float64(78) && !r.Result.Success {
				enc.Encode(object{"method": "turn/completed", "params": object{"threadId": "PRIVATE", "turn": object{"id": "turn", "status": "completed"}}})
				continue
			}
			if r.ID != float64(77) || r.Result.Success {
				os.Exit(2)
			}
			compactEvents(enc, "turn", 160000)
			enc.Encode(object{"method": "item/agentMessage/delta", "params": object{"threadId": "PRIVATE", "turnId": "turn", "itemId": "a", "delta": "hello"}})
			enc.Encode(object{"method": "item/completed", "params": object{"threadId": "PRIVATE", "turnId": "turn", "item": object{"type": "agentMessage", "id": "a", "text": "hello there"}}})
			enc.Encode(object{"method": "turn/completed", "params": object{"threadId": "PRIVATE", "turn": object{"id": "turn", "status": "completed"}}})
		case "thread/unsubscribe":
			respond(object{})
		default:
			os.Exit(2)
		}
	}
	os.Exit(0)
}
func compactEvents(enc *json.Encoder, turn string, used int) {
	item := object{"threadId": "PRIVATE", "turnId": turn, "item": object{"type": "contextCompaction", "id": "item", "private": "PRIVATE"}}
	enc.Encode(object{"method": "item/started", "params": item})
	enc.Encode(object{"method": "thread/tokenUsage/updated", "params": object{"threadId": "PRIVATE", "turnId": turn, "tokenUsage": object{"last": object{"totalTokens": used}, "modelContextWindow": 258400}}})
	enc.Encode(object{"method": "item/completed", "params": item})
}

func TestDesktopSession(t *testing.T) {
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "codex"), []byte(fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestFakeCodex$ -- fake-app\n", exe)), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	h, err := openHub(dir, worker.VM{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	host, pin, err := identity(dir)
	if err != nil {
		t.Fatal(err)
	}
	cert, device, err := identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.state.Devices[device] = Device{ID: device, State: "approved"}
	id := newID()
	h.state.Projects[id] = Project{ID: id, Device: device, State: "approved"}
	foreign := newID()
	h.state.Projects[foreign] = Project{ID: foreign, Device: "someone-else", State: "approved"}
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{host}, ClientAuth: tls.RequireAnyClientCert}
	srv.StartTLS()
	defer srv.Close()
	defer h.shutdown()
	opt := &websocket.DialOptions{HTTPClient: &http.Client{Transport: &http.Transport{TLSClientConfig: pinned(cert, pin)}}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := "wss://" + strings.TrimPrefix(srv.URL, "https://") + "/v1/chat?project="
	if _, resp, err := websocket.Dial(ctx, url+foreign, opt); err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatal("foreign project accepted")
	}
	ws, _, err := websocket.Dial(ctx, url+id, opt)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	read := func(kind string) object {
		t.Helper()
		for {
			_, b, err := ws.Read(ctx)
			if err != nil {
				t.Fatal(kind, err)
			}
			var o object
			if json.Unmarshal(b, &o) != nil || strings.Contains(string(b), "PRIVATE") || o["kind"] == "closed" {
				t.Fatal(string(b))
			}
			if o["kind"] == kind {
				return o
			}
			if o["kind"] != "activity" {
				t.Fatalf("wanted %s, got %s", kind, b)
			}
		}
	}
	send := func(o object) {
		t.Helper()
		b, _ := json.Marshal(o)
		if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}
	read("ready")
	send(object{"kind": "send", "model": "demo", "effort": "high", "text": "hi"})
	chat := read("history")["chat"].(map[string]any)["ID"].(string)
	req := read("command")
	send(object{"kind": "deleteChat", "chat": chat, "text": "hi"})
	read("editError")
	send(object{"kind": "approve", "approval": "stale"})
	send(object{"kind": "decline", "approval": req["approval"]})
	if read("result")["text"] != "Declined by user" {
		t.Fatal("incorrect tool decision")
	}
	checkCompact := func(want float64) {
		t.Helper()
		for read("activity")["text"] != "Compacting context" {
		}
		usage := read("tokens")["usage"].(map[string]any)
		if usage["Last"].(map[string]any)["TotalTokens"] != want || usage["ModelContextWindow"] != float64(258400) {
			t.Fatal(usage)
		}
		if marker := read("message"); marker["role"] != "compact" || marker["text"] != "Context compacted" {
			t.Fatal(marker)
		}
	}
	checkCompact(160000)
	if read("message")["text"] != "hello" || read("message")["text"] != "hello there" {
		t.Fatal("stream failed")
	}
	read("done")
	send(object{"kind": "compact", "chat": chat})
	checkCompact(1200)
	read("done")
	send(object{"kind": "renameChat", "chat": chat, "text": "revised"})
	read("edited")
	send(object{"kind": "select", "chat": "PRIVATE"})
	if read("history")["chat"] != nil {
		t.Fatal("accepted external thread")
	}
	// Closing the socket discards the app-server process and all live
	// conversation state. Reopen through the project storage path.
	ws.CloseNow()
	for {
		h.mu.Lock()
		busy := h.sessions[id].cancel != nil
		h.mu.Unlock()
		if !busy {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	ws, _, err = websocket.Dial(ctx, url+id, opt)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	read("ready")
	send(object{"kind": "select", "chat": chat})
	restored := read("history")
	active := restored["chat"].(map[string]any)
	if restored["live"] != false || active["Title"] != "revised" || active["CompactedThrough"] != float64(4) || !strings.Contains(active["Recap"].(string), "hello there") {
		t.Fatal(active)
	}
	saved := active["Messages"].([]any)
	if len(saved) != 5 || saved[4].(map[string]any)["Role"] != "compact" || saved[3].(map[string]any)["Text"] != "hello there" {
		t.Fatal(saved)
	}
	send(object{"kind": "compact", "chat": chat})
	read("done")
	ws.SetReadLimit(maxChatFrame)
	png, err := os.ReadFile("rofi-cat.png")
	if err != nil {
		t.Fatal(err)
	}
	send(object{"kind": "send", "model": "demo", "chat": chat, "effort": "high", "images": [][]byte{[]byte("not a picture")}})
	read("sendError")
	send(object{"kind": "send", "model": "demo", "chat": chat, "effort": "high", "images": [][]byte{png}})
	read("history")
	preview := read("image")
	if preview["full"] != false || preview["chat"] != chat {
		t.Fatal("missing preview")
	}
	if m := read("message"); m["role"] != "image" || m["index"] != float64(6) {
		t.Fatal(m)
	}
	generated := read("image")
	if generated["id"] == preview["id"] {
		t.Fatal("duplicate ID")
	}
	view := read("command")
	if view["confirm"] != true || view["text"] != `vm_view_image "/work/test.png"` {
		t.Fatal(view)
	}
	send(object{"kind": "decline", "approval": view["approval"]})
	read("result")
	read("done")
	send(object{"kind": "select", "chat": chat})
	read("history")
	read("image")
	read("image")
	send(object{"kind": "image", "chat": chat, "text": "../identity"})
	send(object{"kind": "image", "chat": "foreign", "text": preview["id"]})
	send(object{"kind": "image", "chat": chat, "text": generated["id"]})
	if full := read("image"); full["full"] != true || full["id"] != generated["id"] || full["data"] != base64.StdEncoding.EncodeToString(png) {
		t.Fatal("incorrect original")
	}
	send(object{"kind": "deleteChat", "chat": chat, "text": "hi"})
	read("editError")
	send(object{"kind": "deleteChat", "chat": chat, "text": "revised"})
	if read("edited")["removed"] != chat {
		t.Fatal("wrong chat removed")
	}
	if _, err := os.Stat(filepath.Join(dir, "chats", id+".images", chat)); !os.IsNotExist(err) {
		t.Fatal("chat attachments left behind")
	}
	var left history
	if err := load(filepath.Join(dir, "chats", id+".json"), &left); err != nil || len(left) != 0 {
		t.Fatal(err, left)
	}
	if err = h.decide(device, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err = ws.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("revocation failed")
	}
}

// Run with a disposable empty home. No account lookup or inference.
func TestInstalledCodexProtocol(t *testing.T) {
	if os.Getenv("NYANEX_TEST_CODEX") != "1" {
		t.Skip("set NYANEX_TEST_CODEX=1 to check the installed CLI")
	}
	dir := t.TempDir()
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "CODEX_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(k, dir)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	a, err := startApp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	if _, err = a.call(ctx, "initialize", object{"clientInfo": object{"name": "nyanex", "version": "1"}, "capabilities": object{"experimentalApi": true}}); err != nil {
		t.Fatal(err)
	}
	a.enc.Encode(object{"method": "initialized"})
	list, err := a.call(ctx, "model/list", object{"limit": 100})
	if err != nil || len(list.Result.Data) == 0 {
		t.Fatal("model list", err)
	}
	m := list.Result.Data[0]
	if !m.accepts(m.Default) {
		t.Fatal("unsupported reasoning default")
	}
	if _, err = a.thread(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
}

// Explicit opt-in only. Sends one synthetic prompt using the receiver login.
// Probe only this test's own ephemeral ID, never enumerate account history.
func TestLiveEphemeral(t *testing.T) {
	if os.Getenv("NYANEX_LIVE_CODEX") != "1" {
		t.Skip("requires an explicit live inference request")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var thread string
	func() {
		a, err := startApp(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer a.close()
		models, err := a.init(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var model string
		for _, m := range models {
			if m.accepts("low") {
				model = m.ID
				if m.Preferred {
					break
				}
			}
		}
		if model == "" {
			t.Fatal("no low-effort model available")
		}
		thread, err = a.thread(ctx, model)
		if err != nil {
			t.Fatal(err)
		}
		t.Log("Confirmed ephemeral thread without a transcript path")
		req := a.startTurn(thread, "Reply with exactly NYANEX_OK. Do not use tools.", "low")
		received := false
		for {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case e, ok := <-a.events:
				if !ok {
					t.Fatal("app server closed")
				}
				if e.ID == req && len(e.Error) > 0 {
					t.Fatal("turn rejected")
				}
				if e.ID != nil && e.Method != "" {
					a.deny(e.ID)
					continue
				}
				p := e.Params
				if p.ThreadID != thread {
					continue
				}
				if e.Method == "item/completed" && p.Item.Type == "agentMessage" && strings.Contains(p.Item.Text, "NYANEX_OK") {
					received = true
				}
				if e.Method == "turn/completed" {
					if !received || p.Turn.Status != "completed" {
						t.Fatal("unexpected turn result", p.Turn.Status)
					}
					t.Log("Real low-effort turn completed")
					if os.Getenv("NYANEX_TEST_COMPACT") == "1" {
						req := a.request("thread/compact/start", object{"threadId": thread})
						saw := false
						for {
							select {
							case <-ctx.Done():
								t.Fatal(ctx.Err())
							case e, ok := <-a.events:
								if !ok {
									t.Fatal("server closed")
								}
								if e.ID == req {
									if len(e.Error) > 0 {
										t.Fatal("manual compaction rejected")
									}
									continue
								}
								if e.ID != nil {
									a.deny(e.ID)
									continue
								}
								p := e.Params
								if p.ThreadID != thread {
									continue
								}
								t.Log(e.Method, p.Item.Type, p.Turn.Status, p.TokenUsage.Last.TotalTokens, p.TokenUsage.ModelContextWindow)
								if e.Method == "item/completed" && p.Item.Type == "contextCompaction" {
									saw = true
								}
								if e.Method == "turn/completed" {
									if !saw || p.Turn.Status != "completed" {
										t.Fatal("compaction failed")
									}
									return
								}
							}
						}
					}
					return
				}
			}
		}
	}()
	fresh, err := startApp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.close()
	if _, err = fresh.init(ctx); err != nil {
		t.Fatal(err)
	}
	e, _ := fresh.call(ctx, "thread/resume", object{"threadId": thread})
	var failure struct{ Message string }
	if json.Unmarshal(e.Error, &failure) != nil || !(strings.Contains(failure.Message, "not found") || strings.Contains(failure.Message, "no rollout") || strings.Contains(failure.Message, "unknown thread")) {
		t.Fatal("could not confirm thread absence after restart")
	}
	t.Log("Fresh Codex server could not resume the ephemeral thread")
}
