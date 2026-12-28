package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"nyanex/internal/worker"
)

type chatAction struct{ Kind, Chat, Text, Model, Effort, Approval string }
type message struct{ Role, Text, Output string }
type conversation struct {
	ID, Title, Model, Effort string
	Messages                 []message
	Recap                    string `json:",omitempty"`
	CompactedThrough         int    `json:",omitempty"`
}
type history []conversation

func (hist history) find(id string) int {
	return slices.IndexFunc(hist, func(c conversation) bool { return c.ID == id })
}
func (hist history) summaries() history {
	list := slices.Clone(hist)
	for i := range list {
		list[i].Messages = nil
		list[i].Recap = ""
	}
	return list
}
func parseChat(b []byte) (chatAction, bool) {
	var c chatAction
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		return c, false
	}
	switch c.Kind {
	case "select", "approve", "decline", "stop", "compact", "renameChat", "deleteChat":
		return c, true
	case "send":
		return c, strings.TrimSpace(c.Text) != "" && len(c.Text) <= 32768
	}
	return c, false
}

func (h *Hub) chat(ctx context.Context, cancel context.CancelFunc, ws *websocket.Conn, id string, s *Session) error {
	vm, ok := h.engine.(worker.VM)
	if !ok || vm.Claude || vm.CodexAccess != nil {
		return errors.New("Start the receiver in Codex desktop mode.")
	}
	vm.Chat = true
	ws.SetReadLimit(64 << 10)
	actions := make(chan chatAction, 8)
	go func() {
		defer cancel()
		for {
			t, b, err := ws.Read(ctx)
			if err != nil || t != websocket.MessageText {
				return
			}
			c, valid := parseChat(b)
			if !valid {
				return
			}
			select {
			case actions <- c:
			case <-ctx.Done():
				return
			}
		}
	}()
	send := func(v object) {
		wctx, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		b, _ := json.Marshal(v)
		if ws.Write(wctx, websocket.MessageText, b) != nil {
			cancel()
		}
	}
	status := func(text string) {
		h.mu.Lock()
		s.activity = text
		h.mu.Unlock()
		send(object{"kind": "activity", "text": text})
	}
	status("Connecting to Codex")
	app, err := startApp(ctx)
	if err != nil {
		return err
	}
	defer app.close()
	models, err := app.init(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(h.dir, "chats", id+".json")
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return errors.New("Cannot open chat storage.")
	}
	var chats history
	if err = load(path, &chats); err != nil && !os.IsNotExist(err) {
		return errors.New("Cannot read saved chats.")
	}
	var current *conversation
	persist := func() error {
		if current != nil {
			current.refreshRecap()
		}
		if save(path, chats) != nil {
			return errors.New("Could not save project chats.")
		}
		return nil
	}
	send(object{"kind": "ready", "controls": true, "models": models, "chats": chats.summaries()})
	status("Ready")
	var compactID string
	var manual bool
	var timeout <-chan time.Time
	var thread, turn, startID, approval, command string
	var callID any
	var allow, executing bool
	var vmCancel context.CancelFunc
	var vmDone chan error
	var events chan worker.Event
	var input chan worker.Input
	stopVM := func() {
		if vmCancel != nil {
			vmCancel()
			<-vmDone
			vmCancel = nil
			vmDone = nil
			events = nil
		}
	}
	defer stopVM()
	execute := func() {
		if vmCancel == nil {
			vmCtx, stop := context.WithCancel(ctx)
			vmCancel = stop
			in, out, done := make(chan worker.Input, 1), make(chan worker.Event, 16), make(chan error, 1)
			input, events, vmDone = in, out, done
			status("Starting project VM")
			go func() {
				done <- vm.Run(vmCtx, id, in, func(e worker.Event) {
					select {
					case out <- e:
					case <-vmCtx.Done():
					}
				}, func([]byte) error { return errors.New("unexpected terminal data") })
			}()
		} else {
			status("Running command")
		}
		executing = true
		input <- worker.Input{Data: []byte(command)}
	}
	snapshot := func() {
		send(object{"kind": "history", "live": thread != "", "chat": current, "chats": chats.summaries()})
	}
	finishTool := func(result string) {
		app.answer(callID, result)
		current.Messages = append(current.Messages, message{"command", command, result})
		callID = nil
		approval = ""
		executing = false
		send(object{"kind": "result", "text": result, "command": command})
		status("Thinking")
	}
	var items map[string]int
	reset := func() {
		if thread != "" {
			app.request("thread/unsubscribe", object{"threadId": thread})
		}
		thread = ""
	}
	defer func() {
		if turn != "" {
			_ = persist()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timeout:
			reset()
			turn = ""
			startID = ""
			compactID = ""
			manual = false
			timeout = nil
			send(object{"kind": "done", "text": "timed out during compaction"})
			status("Ready")
		case c := <-actions:
			switch c.Kind {
			case "renameChat", "deleteChat":
				i := chats.find(c.Chat)
				reject := func(text string) { send(object{"kind": "editError", "text": text}) }
				if turn != "" || i < 0 {
					reject("Chat is busy or unavailable.")
					continue
				}
				removed := ""
				if c.Kind == "renameChat" {
					title := strings.TrimSpace(c.Text)
					if title == "" || len([]rune(title)) > 100 || strings.ContainsAny(title, "\r\n") || clean(title) != title {
						reject("Use a single line of 1–100 characters.")
						continue
					}
					chats[i].Title = title
				} else {
					if chats[i].Title != c.Text {
						reject("The chat changed. Confirm deletion again.")
						continue
					}
					keep := ""
					if current != nil {
						keep = current.ID
					}
					removed = c.Chat
					chats = slices.Delete(chats, i, i+1)
					if keep == removed {
						reset()
						current = nil
					} else if keep != "" {
						current = &chats[chats.find(keep)]
					}
				}
				if err := persist(); err != nil {
					return err
				}
				send(object{"kind": "edited", "chats": chats.summaries(), "removed": removed})
			case "compact":
				if turn != "" || thread == "" || current == nil || current.ID != c.Chat {
					send(object{"kind": "done", "text": "needs an idle, active conversation"})
					continue
				}
				status("Compacting context")
				turn = "pending"
				manual = true
				items = map[string]int{}
				compactID = app.request("thread/compact/start", object{"threadId": thread})
				timeout = time.After(3 * time.Minute)
			case "select":
				if turn != "" {
					continue
				}
				reset()
				current = nil
				if i := chats.find(c.Chat); i >= 0 {
					current = &chats[i]
				}
				snapshot()
			case "send":
				if turn != "" || (current == nil && c.Chat != "") || (current != nil && current.ID != c.Chat) {
					continue
				}
				if !slices.ContainsFunc(models, func(m modelChoice) bool { return m.ID == c.Model && m.accepts(c.Effort) }) {
					return errors.New("Choose a supported model and reasoning effort.")
				}
				if current == nil {
					if len(chats) >= 256 {
						return errors.New("Project chat limit reached.")
					}
					title := []rune(strings.Join(strings.Fields(c.Text), " "))
					chats = append(history{{ID: newID(), Title: string(title[:min(len(title), 64)])}}, chats...)
					current = &chats[0]
				}
				prompt := c.Text
				if current.Model != c.Model {
					reset()
				}
				if thread == "" {
					status("Starting conversation")
					thread, err = app.thread(ctx, c.Model)
					if err != nil {
						return err
					}
					prompt = current.resumePrompt(prompt)
				}
				current.Model = c.Model
				current.Effort = c.Effort
				current.Messages = append(current.Messages, message{"user", c.Text, ""})
				if err := persist(); err != nil {
					return err
				}
				snapshot()
				status("Thinking")
				items = map[string]int{}
				turn = "pending"
				startID = app.startTurn(thread, prompt, c.Effort)
			case "approve", "decline":
				if approval == "" || approval != c.Approval || executing {
					continue
				}
				if c.Kind == "decline" {
					finishTool("Declined by user")
					continue
				}
				allow = c.Text == "session"
				execute()
			case "stop":
				if turn == "" {
					continue
				}
				if turn != "pending" {
					app.request("turn/interrupt", object{"threadId": thread, "turnId": turn})
				}
				if callID != nil {
					finishTool("Interrupted")
				}
				if vmCancel != nil {
					status("Stopping VM")
					stopVM()
				}
				reset()
				turn = ""
				manual = false
				compactID = ""
				timeout = nil
				startID = ""
				if err := persist(); err != nil {
					return err
				}
				send(object{"kind": "done", "text": "interrupted"})
				status("Ready")
			}
		case err := <-vmDone:
			vmCancel()
			vmCancel = nil
			vmDone = nil
			events = nil
			if executing {
				finishTool("VM unavailable. Check worker setup on the receiver.")
			}
			if err != nil {
				h.mu.Lock()
				s.activity = "VM failed. Check worker setup."
				h.mu.Unlock()
			}
		case e := <-events:
			switch e.Kind {
			case "shell":
				if executing {
					finishTool(clean(e.Text))
				}
			case "usage":
				h.mu.Lock()
				s.usage = e.Text
				h.mu.Unlock()
				send(object{"kind": "usage", "text": e.Text})
			case "activity":
				status("Running command")
			}
		case e, ok := <-app.events:
			if !ok {
				return errors.New("Codex disconnected. Reopen the project.")
			}
			if compactID != "" && e.ID == compactID && e.Method == "" {
				compactID = ""
				if len(e.Error) > 0 {
					timeout = nil
					manual = false
					turn = ""
					send(object{"kind": "done", "text": "could not compact context"})
					status("Ready")
				}
				continue
			}
			if startID != "" && e.ID == startID && e.Method == "" {
				if len(e.Error) > 0 || e.Result.Turn.ID == "" {
					return errors.New("Could not start turn. Check model availability and receiver sign-in.")
				}
				if turn == "pending" {
					turn = e.Result.Turn.ID
				}
				startID = ""
				continue
			}
			p := e.Params
			if e.Method != "" && e.ID != nil {
				if manual || e.Method != "item/tool/call" || p.ThreadID != thread || p.TurnID != turn || turn == "" || p.Tool != "vm_shell" || p.Arguments.Command == "" || len(p.Arguments.Command) > 64<<10 {
					app.deny(e.ID)
					continue
				}
				if callID != nil {
					app.answer(e.ID, "Busy. Retry commands sequentially.")
					continue
				}
				command = p.Arguments.Command
				callID = e.ID
				approval = newID()
				send(object{"kind": "command", "text": command, "approval": approval, "confirm": !allow})
				if allow {
					execute()
				} else {
					status("Waiting for approval")
				}
				continue
			}
			if p.ThreadID != thread || thread == "" {
				continue
			}
			if e.Method == "thread/tokenUsage/updated" && (turn == "" || p.TurnID == turn) {
				send(object{"kind": "tokens", "usage": p.TokenUsage})
				continue
			}
			if turn == "" {
				continue
			}
			if e.Method == "turn/started" && turn == "pending" {
				turn = p.Turn.ID
			}
			if p.TurnID != "" && p.TurnID != turn {
				continue
			}
			if p.Item.Type == "contextCompaction" {
				switch e.Method {
				case "item/started":
					status("Compacting context")
				case "item/completed":
					current.CompactedThrough = len(current.Messages)
					current.Messages = append(current.Messages, message{Role: "compact", Text: "Context compacted"})
					if err := persist(); err != nil {
						return err
					}
					// Use the indexed message stream so earlier clients keep
					// subsequent text and tool results aligned as well.
					send(object{"kind": "message", "role": "compact", "index": current.CompactedThrough, "text": "Context compacted", "replace": true})
					if !manual {
						status("Thinking")
					}
				}
				continue
			}
			switch e.Method {
			case "item/agentMessage/delta", "item/plan/delta", "item/reasoning/summaryTextDelta", "item/completed":
				key, text, role := p.ItemID, p.Delta, "assistant"
				if e.Method == "item/reasoning/summaryTextDelta" {
					role = "summary"
				}
				replace := e.Method == "item/completed"
				if replace {
					key, text = p.Item.ID, p.Item.Text
					switch p.Item.Type {
					case "agentMessage", "plan":
					case "reasoning":
						role = "summary"
						text = strings.Join(p.Item.Summary, "\n")
					default:
						continue
					}
				}
				if text == "" {
					continue
				}
				i, found := items[key]
				if !found {
					i = len(current.Messages)
					items[key] = i
					current.Messages = append(current.Messages, message{Role: role})
				}
				if replace {
					current.Messages[i].Text = text
				} else {
					current.Messages[i].Text += text
				}
				send(object{"kind": "message", "index": i, "role": role, "text": text, "replace": replace})
			case "turn/completed":
				if p.Turn.ID != turn {
					continue
				}
				if callID != nil {
					return errors.New("Turn ended during a command.")
				}
				turn = ""
				manual = false
				compactID = ""
				timeout = nil
				startID = ""
				if err := persist(); err != nil {
					return err
				}
				send(object{"kind": "done", "text": p.Turn.Status})
				status("Ready")
			}
		}
	}
}
