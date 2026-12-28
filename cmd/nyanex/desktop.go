package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Don't replace a working profile until the new receiver has confirmed
// the device. A pending device is valid while awaiting local approval.
func pairDesktop(c *Client, saveTo string) (Snapshot, error) {
	if err := c.checkNetwork(false); err != nil {
		return Snapshot{}, err
	}
	s, err := c.call("pair", &Action{Name: c.cfg.Name})
	if err != nil {
		return Snapshot{}, err
	}
	if s.Device.ID != c.id || (s.Device.State != "pending" && s.Device.State != "approved") {
		return Snapshot{}, errors.New("unexpected receiver pairing response")
	}
	if saveTo != "" {
		if err := save(saveTo, c.cfg); err != nil {
			return Snapshot{}, err
		}
	}
	return s, nil
}

// The desktop owns these pipes. Reuse the Go client for identity, interface
// binding and TLS pinning without opening a local control port.
func desktop(dir string, setup bool) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := json.NewEncoder(os.Stdout)
	var mu sync.Mutex
	emit := func(v any) error { mu.Lock(); defer mu.Unlock(); return out.Encode(v) }
	lines := make(chan []byte, 8)
	go func() {
		defer cancel()
		scan := bufio.NewScanner(os.Stdin)
		scan.Buffer(nil, maxChatFrame)
		for scan.Scan() {
			select {
			case lines <- []byte(scan.Text()):
			case <-ctx.Done():
				return
			}
		}
	}()
	path := filepath.Join(dir, "connection.json")
	var c *Client
	var state Snapshot
	var err error
	if _, statErr := os.Stat(path); setup || os.IsNotExist(statErr) {
		for {
			event := object{"kind": "setup", "canBack": statErr == nil}
			if err != nil {
				event["text"] = err.Error()
				err = nil
			}
			if err := emit(event); err != nil {
				return err
			}
			var cfg ClientConfig
			select {
			case <-ctx.Done():
				return nil
			case b := <-lines:
				if json.Unmarshal(b, &cfg) != nil {
					continue
				}
			}
			if !validName(cfg.Name) || decodePin(cfg.Pin) != nil {
				continue
			}
			if cfg.Network == "" {
				cfg.Address = localAddr
			} else {
				addr, ok := ztEndpoint(cfg.Address)
				if !ok || !networkID(cfg.Network) {
					continue
				}
				cfg.Address = addr
			}
			c, err = clientForProfile(dir, ClientConfig{Name: cfg.Name, Pin: cfg.Pin, Network: cfg.Network, Address: cfg.Address})
			if err != nil {
				continue
			}
			state, err = pairDesktop(c, path)
			if err == nil {
				break
			}
			c.http.CloseIdleConnections()
		}
	} else {
		c, err = client(dir)
		if err != nil {
			return err
		}
		state, err = pairDesktop(c, "")
		if err != nil {
			return err
		}
	}
	defer c.http.CloseIdleConnections()
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	checking := false
	for {
		if !checking && state.Device.State == "approved" && len(desktopBundle) > 0 && os.Getenv("NYANEX_BUNDLE_DIR") != "" {
			checking = true
			go c.watchDesktopUpdates(ctx, dir, emit)
		}
		emit(object{"kind": "status", "snapshot": state, "fingerprint": c.id})
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case b := <-lines:
			var req struct{ Kind, Text, Project string }
			if json.Unmarshal(b, &req) != nil {
				continue
			}
			switch req.Kind {
			case "renameProject", "deleteProject":
				path := "projects/rename"
				if req.Kind == "deleteProject" {
					path = "projects/delete"
				}
				if _, err = c.call(path, &Action{Project: req.Project, Name: req.Text}); err != nil {
					emit(object{"kind": "editError", "text": err.Error()})
				} else {
					emit(object{"kind": "edited"})
				}
			case "project":
				if _, err = c.call("projects", &Action{Name: req.Text}); err != nil {
					emit(object{"kind": "error", "text": err.Error()})
				}
			case "open":
				ws, r, err := websocket.Dial(ctx, "wss://"+c.cfg.Address+"/v1/chat?project="+url.QueryEscape(req.Text), &websocket.DialOptions{HTTPClient: c.http})
				if err != nil {
					if r != nil {
						return fmt.Errorf("Project unavailable (HTTP %d). Check approval and close any other open project.", r.StatusCode)
					}
					return err
				}
				defer ws.CloseNow()
				ws.SetReadLimit(32 << 20)
				go func() {
					defer cancel()
					for {
						select {
						case <-ctx.Done():
							return
						case b := <-lines:
							if ws.Write(ctx, websocket.MessageText, b) != nil {
								return
							}
						}
					}
				}()
				for {
					t, b, err := ws.Read(ctx)
					if err != nil || t != websocket.MessageText {
						return errors.New("Receiver disconnected.")
					}
					if err = emit(json.RawMessage(b)); err != nil {
						return err
					}
				}
			}
		}
		state, err = c.call("status", nil)
		if err != nil {
			return err
		}
	}
}
