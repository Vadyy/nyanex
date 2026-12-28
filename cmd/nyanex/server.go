package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/coder/websocket"
	"io"
	"net/http"
	"nyanex/internal/worker"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type Device struct {
	ID, Name, State string
	Seen            time.Time
}
type Project struct{ ID, Device, Name, State string }
type State struct {
	Devices  map[string]Device
	Projects map[string]Project
}
type Card struct {
	Project
	Activity, Usage string
	Busy            bool
}
type Snapshot struct {
	ProjectEditing bool   `json:",omitempty"`
	Agent          string `json:",omitempty"`
	SetupNeeded    bool
	Device         Device
	Projects       []Card
}
type Session struct {
	activity, usage string
	cancel          context.CancelFunc
}
type runner interface {
	Run(context.Context, string, <-chan worker.Input, func(worker.Event), func([]byte) error) error
}
type Hub struct {
	mu       sync.Mutex
	dir      string
	state    State
	sessions map[string]*Session
	engine   runner
	wg       sync.WaitGroup
	stopping bool
}

func openHub(dir string, engine runner) (*Hub, error) {
	h := &Hub{dir: dir, engine: engine, sessions: map[string]*Session{}, state: State{map[string]Device{}, map[string]Project{}}}
	err := load(filepath.Join(dir, "state.json"), &h.state)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if h.state.Devices == nil || h.state.Projects == nil {
		return nil, errors.New("invalid saved approval state")
	}
	for id, d := range h.state.Devices {
		d.Seen = time.Time{}
		h.state.Devices[id] = d
	}
	return h, nil
}

// Commit on disk before exposing an approval to any request. Caller holds mu.
func (h *Hub) commit(edit func(*State)) error {
	next := State{map[string]Device{}, map[string]Project{}}
	for k, v := range h.state.Devices {
		next.Devices[k] = v
	}
	for k, v := range h.state.Projects {
		next.Projects[k] = v
	}
	edit(&next)
	if err := save(filepath.Join(h.dir, "state.json"), next); err != nil {
		return err
	}
	h.state = next
	return nil
}
func (h *Hub) decide(id string, allow bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, isDevice := h.state.Devices[id]
	p, isProject := h.state.Projects[id]
	if !isDevice && !isProject {
		return errors.New("item no longer exists")
	}
	current := p.State
	if isDevice {
		current = d.State
	}
	if current == "revoked" || (allow && current != "pending") {
		return errors.New("item has already been decided")
	}
	if allow && isProject && h.state.Devices[p.Device].State != "approved" {
		return errors.New("approve the device first")
	}
	state := "revoked"
	if allow {
		state = "approved"
	}
	if err := h.commit(func(s *State) {
		if isDevice {
			d.State = state
			s.Devices[id] = d
			if !allow {
				for k, v := range s.Projects {
					if v.Device == id {
						v.State = state
						s.Projects[k] = v
					}
				}
			}
		} else {
			p.State = state
			s.Projects[id] = p
		}
	}); err != nil {
		return err
	}
	if !allow {
		for k, t := range h.sessions {
			if (k == id || h.state.Projects[k].Device == id) && t.cancel != nil {
				t.cancel()
			}
		}
	}
	return nil
}
func (h *Hub) cards(device string) []Card {
	var list []Card
	for _, p := range h.state.Projects {
		if device != "" && p.Device != device {
			continue
		}
		c := Card{Project: p}
		if t := h.sessions[p.ID]; t != nil {
			c.Activity = t.activity
			c.Usage = t.usage
			c.Busy = t.cancel != nil
		}
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name == list[j].Name {
			return list[i].ID < list[j].ID
		}
		return list[i].Name < list[j].Name
	})
	return list
}

type Action struct {
	Name    string
	Project string `json:",omitempty"`
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || len(r.TLS.PeerCertificates) != 1 {
		http.Error(w, "device certificate required", 403)
		return
	}
	id := peerID(r.TLS.PeerCertificates[0])
	if id == "" {
		http.Error(w, "invalid device key", 403)
		return
	}
	if r.Method == "GET" && (r.URL.Path == "/v1/terminal" || r.URL.Path == "/v1/chat") {
		h.attach(w, r, id)
		return
	}
	if r.Method == "GET" && (r.URL.Path == "/v1/update" || r.URL.Path == "/v1/update/file") {
		h.serveUpdate(w, r, id)
		return
	}
	var a Action
	if r.Method == http.MethodPost {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&a); err != nil || dec.Decode(&struct{}{}) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
	} else if r.Method != http.MethodGet {
		http.Error(w, "method", 405)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	d, known := h.state.Devices[id]
	route := r.Method + " " + r.URL.Path
	fail := func(code int, msg string) { http.Error(w, msg, code) }
	if route == "GET /v1/health" {
		state := "unknown"
		if known {
			state = d.State
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Snapshot{Device: Device{State: state}})
		return
	}
	if route == "POST /v1/pair" && !known {
		if !validName(a.Name) {
			fail(400, "use a short device name")
			return
		}
		if len(h.state.Devices) >= 64 {
			fail(429, "device registry full")
			return
		}
		d = Device{ID: id, Name: a.Name, State: "pending"}
		if err := h.commit(func(s *State) { s.Devices[id] = d }); err != nil {
			fail(500, "could not save device")
			return
		}
		known = true
	}
	if !known || d.State == "revoked" {
		fail(403, "device is unknown or revoked")
		return
	}
	d.Seen = time.Now()
	h.state.Devices[id] = d
	snapshot := Snapshot{Device: d}
	switch route {
	case "POST /v1/pair", "GET /v1/status":
		if d.State == "approved" {
			snapshot.ProjectEditing = true
			snapshot.Projects = h.cards(id)
			if agent, ok := h.engine.(interface{ Name() string }); ok {
				snapshot.Agent = agent.Name()
			}
			if check, ok := h.engine.(interface{ Ready() error }); ok {
				snapshot.SetupNeeded = check.Ready() != nil
			}
		}
	case "POST /v1/projects/rename", "POST /v1/projects/delete":
		p, exists := h.state.Projects[a.Project]
		if !exists || p.ID != a.Project || p.Device != id || d.State != "approved" || (p.State != "approved" && p.State != "pending") {
			fail(403, "project unavailable")
			return
		}
		if t := h.sessions[p.ID]; t != nil && t.cancel != nil {
			fail(409, "close the project before editing it")
			return
		}
		if route == "POST /v1/projects/delete" {
			if a.Name != p.Name {
				fail(409, "project changed, confirm deletion again")
				return
			}
			if h.removeProject(p) != nil {
				fail(500, "project cleanup failed, check receiver storage")
				return
			}
		} else {
			if !validName(a.Name) {
				fail(400, "use 1–64 letters, digits, spaces, dots, dashes or underscores")
				return
			}
			for _, other := range h.state.Projects {
				if other.ID != p.ID && other.Device == id && other.Name == a.Name && other.State != "revoked" {
					fail(409, "project name already in use")
					return
				}
			}
			p.Name = a.Name
			if h.commit(func(s *State) { s.Projects[p.ID] = p }) != nil {
				fail(500, "could not rename project")
				return
			}
		}
	case "POST /v1/projects":
		if d.State != "approved" {
			fail(403, "approve the device on the host first")
			return
		}
		if !validName(a.Name) {
			fail(400, "use a project name of 1–64 letters, digits, spaces, dots, dashes or underscores")
			return
		}
		for _, p := range h.state.Projects {
			if p.Device == id && p.Name == a.Name && p.State != "revoked" {
				fail(409, "project already requested")
				return
			}
		}
		if len(h.state.Projects) >= 128 {
			fail(429, "project limit reached")
			return
		}
		p := Project{newID(), id, a.Name, "pending"}
		if err := h.commit(func(s *State) { s.Projects[p.ID] = p }); err != nil {
			fail(500, "could not save request")
			return
		}
	default:
		fail(404, "unknown action")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(snapshot)
}

// Terminal and desktop sessions share approval, exclusivity and revocation.
func (h *Hub) attach(w http.ResponseWriter, r *http.Request, device string) {
	id := r.URL.Query().Get("project")
	h.mu.Lock()
	p, exists := h.state.Projects[id]
	if h.stopping || !exists || p.Device != device || p.State != "approved" || h.state.Devices[device].State != "approved" {
		h.mu.Unlock()
		http.Error(w, "local project and device approval required", 403)
		return
	}
	if vm, ok := h.engine.(worker.VM); ok && r.URL.Path == "/v1/terminal" && !vm.Claude && vm.CodexAccess == nil {
		h.mu.Unlock()
		http.Error(w, "Use the Nyanex desktop client", 403)
		return
	}
	for _, t := range h.sessions {
		if t.cancel != nil {
			h.mu.Unlock()
			http.Error(w, "a project VM is already open", 409)
			return
		}
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		h.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	t := &Session{activity: "booting project VM", cancel: cancel}
	h.sessions[id] = t
	h.wg.Add(1)
	h.mu.Unlock()
	defer h.wg.Done()
	defer cancel()
	defer ws.CloseNow()
	chat := r.URL.Path == "/v1/chat"
	pingTimeout := 5 * time.Second
	if chat {
		// A pong can queue behind a multi-megabyte image on a slow uplink.
		pingTimeout = 60 * time.Second
	}
	go func() {
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				probe, stop := context.WithTimeout(ctx, pingTimeout)
				e := ws.Ping(probe)
				stop()
				if e != nil {
					cancel()
					return
				}
				h.mu.Lock()
				d := h.state.Devices[device]
				d.Seen = time.Now()
				h.state.Devices[device] = d
				h.mu.Unlock()
			}
		}
	}()
	if chat {
		err = h.chat(ctx, cancel, ws, id, t)
	} else {
		ws.SetReadLimit(16 << 10)
		input := make(chan worker.Input, 16)
		go func() {
			defer cancel()
			for {
				typ, b, e := ws.Read(ctx)
				if e != nil || typ != websocket.MessageText {
					return
				}
				var in worker.Input
				if json.Unmarshal(b, &in) != nil || !in.Valid() || in.Stop {
					return
				}
				select {
				case input <- in:
				case <-ctx.Done():
					return
				}
			}
		}()
		send := func(b []byte) error {
			tctx, stop := context.WithTimeout(ctx, 5*time.Second)
			defer stop()
			return ws.Write(tctx, websocket.MessageBinary, b)
		}
		err = h.engine.Run(ctx, id, input, func(e worker.Event) {
			if e.Kind == "clipboard" {
				wctx, stop := context.WithTimeout(ctx, 5*time.Second)
				defer stop()
				_ = ws.Write(wctx, websocket.MessageText, []byte(clipboardPrefix+base64.StdEncoding.EncodeToString([]byte(e.Text))))
				return
			}
			if e.Kind == "activity" && e.Text == "Updating project worker…" {
				_ = send([]byte(e.Text + "\r\n"))
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			if e.Kind == "usage" {
				t.usage = e.Text
			} else if e.Kind == "activity" {
				t.activity = e.Text
			}
		}, send)
	}
	reason := "session closed"
	if err != nil && ctx.Err() == nil {
		reason = clean(err.Error())
		if len(reason) > 600 {
			reason = reason[:600]
		}
	}
	h.mu.Lock()
	t.activity = reason
	t.cancel = nil
	t.usage = ""
	h.mu.Unlock()
	if ctx.Err() == nil {
		end, c := context.WithTimeout(ctx, time.Second)
		if chat {
			b, _ := json.Marshal(object{"kind": "closed", "text": reason})
			ws.Write(end, websocket.MessageText, b)
		} else {
			ws.Write(end, websocket.MessageText, []byte(reason))
		}
		c()
	}
}
func (h *Hub) shutdown() {
	h.mu.Lock()
	h.stopping = true
	for _, t := range h.sessions {
		if t.cancel != nil {
			t.cancel()
		}
	}
	h.mu.Unlock()
	h.wg.Wait()
}
func (h *Hub) stop(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.sessions[id]; t != nil && t.cancel != nil {
		t.cancel()
	}
}
