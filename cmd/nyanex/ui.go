package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	mauve = lipgloss.NewStyle().Foreground(lipgloss.Color("#cba6f7")).Bold(true)
	blue  = lipgloss.NewStyle().Foreground(lipgloss.Color("#89b4fa"))
	green = lipgloss.NewStyle().Foreground(lipgloss.Color("#a6e3a1"))
	muted = lipgloss.NewStyle().Foreground(lipgloss.Color("#a6adc8"))
	peach = lipgloss.NewStyle().Foreground(lipgloss.Color("#fab387"))
	ink   = lipgloss.NewStyle().Foreground(lipgloss.Color("#cdd6f4"))
)

type row struct {
	id, name, state, detail, device string
	project, busy                   bool
}
type panel struct {
	agent                                                             string
	updateCtx                                                         context.Context
	clientDir, updateError                                            string
	nextUpdate                                                        time.Time
	checking, restart                                                 bool
	update                                                            *stagedRelease
	invite                                                            string
	host                                                              *Hub
	client                                                            *Client
	rows                                                              []row
	index, width, height                                              int
	deviceState, notice, mode, input, identity, workerState, selected string
	waiting                                                           bool
}
type refreshed struct {
	agent       string
	workerState string
	rows        []row
	state       string
	err         error
}
type loginFinished struct{ err error }
type setupFinished struct{ err error }
type result struct{ err error }
type tick time.Time

func pulse() tea.Cmd { return tea.Tick(2*time.Second, func(t time.Time) tea.Msg { return tick(t) }) }
func (m panel) refresh() tea.Msg {
	var r refreshed
	if m.host != nil {
		m.host.mu.Lock()
		defer m.host.mu.Unlock()
		for _, d := range m.host.state.Devices {
			r.rows = append(r.rows, row{id: d.ID, name: d.Name, state: d.State, detail: age(d.Seen)})
		}
		sort.Slice(r.rows, func(i, j int) bool { return r.rows[i].id < r.rows[j].id })
		for _, c := range m.host.cards("") {
			if !c.Busy {
				var disk syscall.Stat_t
				if syscall.Stat(filepath.Join(m.host.dir, "projects", c.ID, "project.qcow2"), &disk) == nil {
					c.Usage = fmt.Sprintf("VM off · disk %d MiB allocated", (disk.Blocks*512)>>20)
				}
			}
			r.rows = append(r.rows, row{id: c.ID, name: c.Name, state: c.State, project: true, busy: c.Busy, device: m.host.state.Devices[c.Device].Name, detail: strings.TrimSpace(c.Activity + "  " + c.Usage)})
		}
	} else {
		s, e := m.client.call("pair", &Action{Name: m.client.cfg.Name})
		if s.Agent == "Codex" || s.Agent == "Codex CLI" || s.Agent == "Claude Code" {
			r.agent = s.Agent
		}
		if s.SetupNeeded {
			r.workerState = "Waiting for receiver setup"
		}
		r.err = e
		r.state = s.Device.State
		for _, c := range s.Projects {
			r.rows = append(r.rows, row{id: c.ID, name: c.Name, state: c.State, project: true, busy: c.Busy, detail: c.Activity})
		}
	}
	return r
}
func (m panel) Init() tea.Cmd { return m.refresh }
func (m panel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = v.Width
		m.height = v.Height
	case tick:
		return m, m.refresh
	case refreshed:
		if v.err != nil {
			m.notice = clean(v.err.Error())
			m.deviceState = "disconnected"
		} else {
			if m.client != nil {
				m.workerState = v.workerState
				m.agent = v.agent
			}
			m.rows = v.rows
			m.deviceState = v.state
			if m.selected != "" {
				for i, r := range m.rows {
					if r.id == m.selected {
						m.index = i
						break
					}
				}
			}
			m.index = max(0, min(m.index, len(m.rows)-1))
			if len(m.rows) > 0 {
				m.selected = m.rows[m.index].id
			}
		}
		if m.client != nil && m.updateCtx != nil && m.deviceState == "approved" && !m.checking && time.Now().After(m.nextUpdate) {
			m.checking = true
			m.nextUpdate = time.Now().Add(time.Minute)
			return m, tea.Batch(pulse(), func() tea.Msg { s, e := m.client.checkUpdate(m.updateCtx, m.clientDir); return updateCheck{s, e} })
		}
		return m, pulse()
	case updateCheck:
		m.checking = false
		m.updateError = ""
		if v.err != nil {
			m.updateError = "Update check: " + clean(v.err.Error())
		} else {
			m.update = v.ready
		}
		return m, nil
	case loginFinished:
		if v.err != nil {
			m.notice = "ChatGPT sign-in incomplete. Run nyanex codex-login for details."
		} else {
			m.notice = "Sign-in complete."
		}
	case setupFinished:
		m.workerState = ""
		if check, ok := m.host.engine.(interface{ Ready() error }); ok {
			if e := check.Ready(); e != nil {
				m.workerState = e.Error()
			}
		}
		if v.err != nil {
			m.notice = "Worker setup incomplete. Press w to retry."
		} else {
			m.notice = "Worker ready."
		}
		return m, nil
	case result:
		m.waiting = false
		if v.err != nil {
			m.notice = clean(v.err.Error())
		} else {
			m.notice = "Saved."
		}
		return m, nil
	case tea.KeyMsg:
		key := v.String()
		if key == "ctrl+c" {
			return m, tea.Quit
		}
		if m.mode == "setup" {
			if key == "esc" || key == "p" {
				m.mode = ""
			}
			return m, nil
		}
		if m.mode == "name" {
			switch key {
			case "esc":
				m.mode = ""
			case "backspace":
				_, n := utf8.DecodeLastRuneInString(m.input)
				m.input = m.input[:len(m.input)-n]
			case "enter":
				if !validName(m.input) {
					m.notice = "Use 1–64 letters, digits, spaces, dots, dashes or underscores."
					return m, nil
				}
				name := m.input
				m.mode = ""
				m.waiting = true
				return m, func() tea.Msg { _, err := m.client.call("projects", &Action{Name: name}); return result{err} }
			default:
				if v.Type == tea.KeyRunes || v.Type == tea.KeySpace {
					if len(m.input)+len(string(v.Runes)) <= 64 {
						m.input += string(v.Runes)
					}
				}
			}
			return m, nil
		}
		if m.mode == "revoke" {
			m.mode = ""
			if key == "y" {
				id := m.input
				return m, func() tea.Msg { return result{m.host.decide(id, false)} }
			}
			return m, nil
		}
		switch key {
		case "r":
			if m.client != nil && m.update != nil && !m.update.managed && m.deviceState == "approved" {
				m.restart = true
				return m, tea.Quit
			}
			if m.host != nil && m.index < len(m.rows) && m.rows[m.index].state != "revoked" {
				m.mode = "revoke"
				m.input = m.rows[m.index].id
			}
		case "p":
			m.mode = "setup"
		case "q":
			return m, tea.Quit
		case "l":
			if m.host != nil && (m.agent == "Codex" || m.agent == "Codex CLI") {
				self, e := os.Executable()
				if e != nil {
					m.notice = e.Error()
					break
				}
				for _, r := range m.rows {
					if r.busy {
						m.notice = "Stop the VM before signing in."
						return m, nil
					}
				}
				return m, tea.ExecProcess(exec.Command(self, "codex-login"), func(err error) tea.Msg { return loginFinished{err} })
			}
		case "w":
			if m.host != nil && m.workerState != "" {
				self, e := os.Executable()
				if e != nil {
					m.notice = e.Error()
					break
				}
				return m, tea.ExecProcess(exec.Command(self, "setup-worker"), func(err error) tea.Msg { return setupFinished{err} })
			}
		case "up", "k":
			m.index = max(0, m.index-1)
		case "down", "j":
			m.index = min(max(0, len(m.rows)-1), m.index+1)
		case "n":
			if m.client != nil && m.deviceState == "approved" && !m.waiting {
				m.mode = "name"
				m.input = ""
				m.notice = ""
			}
		case "a", "s", "enter":
			if m.index >= len(m.rows) {
				break
			}
			r := m.rows[m.index]
			if m.host != nil {
				switch key {
				case "a":
					if r.state == "pending" {
						return m, func() tea.Msg { return result{m.host.decide(r.id, true)} }
					}
				case "s":
					if r.busy {
						m.host.stop(r.id)
					}
				}
			} else if key == "enter" && r.state == "approved" {
				if m.workerState != "" {
					m.notice = "Waiting for VM setup on the receiver."
					return m, nil
				}
				self, e := os.Executable()
				if e != nil {
					m.notice = e.Error()
					break
				}
				return m, tea.ExecProcess(exec.Command(self, "attach", r.id), func(e error) tea.Msg { return result{e} })
			}
		}
		if m.index < len(m.rows) {
			m.selected = m.rows[m.index].id
		}
	}
	return m, nil
}
func (m panel) View() string {
	width, height := m.width, m.height
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	var selected row
	if m.index >= 0 && m.index < len(m.rows) {
		selected = m.rows[m.index]
	}
	var devices, projects []row
	online, active := 0, 0
	for _, r := range m.rows {
		if r.project {
			projects = append(projects, r)
			if r.busy {
				active++
			}
		} else {
			devices = append(devices, r)
			if r.detail == "connected" {
				online++
			}
		}
	}
	title := "Client"
	status := m.deviceState
	if m.host != nil {
		title = "Server"
		if m.agent != "" {
			title += " · " + m.agent
		}
		status = fmt.Sprintf("%d connected  ·  %d active project(s)", online, active)
	} else if m.client != nil {
		status = m.client.cfg.Name + "  ·  " + status
	}
	header := mauve.Render(" /ᐠ. .ᐟ\\  nyanex") + "  " + blue.Render(title)
	wrap := func(s string) []string { return strings.Split(ansi.Hardwrap(s, width, false), "\n") }
	var footer []string
	if m.client != nil && m.update != nil && m.deviceState == "approved" {
		msg := fmt.Sprintf("Update ready · build %d", m.update.s.Release.Version)
		if m.update.managed {
			msg = fmt.Sprintf("Build %d available · update your Nix package", m.update.s.Release.Version)
		}
		footer = append(footer, wrap(green.Render(msg))...)
	}
	if m.updateError != "" {
		footer = append(footer, wrap(peach.Render(m.updateError))...)
	}
	if m.workerState != "" {
		footer = append(footer, wrap(peach.Render(m.workerState))...)
	}
	if m.notice != "" {
		footer = append(footer, wrap(peach.Render(m.notice))...)
	}
	footer = append(footer, muted.Render(status))
	keys := []string{}
	if m.mode == "setup" {
		keys = []string{"esc back"}
	} else if m.mode == "name" {
		footer = append(footer, wrap(blue.Render("Project name  › ")+m.input+"▏")...)
		keys = []string{"enter request", "esc cancel"}
	} else if m.mode == "revoke" {
		footer = append(footer, peach.Render("Revoke access and stop its worker?"))
		keys = []string{"y revoke", "esc cancel"}
	} else {
		if len(m.rows) > 0 {
			keys = append(keys, "↑↓ select")
		}
		if m.host != nil {
			if (m.agent == "Codex" || m.agent == "Codex CLI") && active == 0 {
				keys = append(keys, "l sign in")
			}
			if m.workerState != "" {
				keys = append(keys, "w set up VM")
			}
			if selected.state == "pending" {
				keys = append(keys, "a approve")
			}
			if selected.id != "" && selected.state != "revoked" {
				keys = append(keys, "r revoke")
			}
			if selected.busy {
				keys = append(keys, "s stop session")
			}
		} else if m.deviceState == "approved" {
			if m.update != nil && !m.update.managed {
				keys = append(keys, "r restart")
			}
			keys = append(keys, "n new project")
			if selected.state == "approved" && m.workerState == "" {
				label := "terminal"
				if m.agent != "" {
					label = m.agent
				}
				keys = append(keys, "enter open "+label)
			}
		}
		keys = append(keys, "p setup", "q quit")
	}
	footer = append(footer, strings.Split(ansi.Wrap(blue.Render(strings.Join(keys, "   ")), width, ""), "\n")...)
	if len(footer) >= height {
		footer = footer[len(footer)-height:]
	}
	room := height - len(footer)
	body := []string{header, ""}
	var details []string
	if selected.project {
		details = wrap(muted.Render("Project  " + selected.id))
		if selected.device != "" {
			details = append(details, muted.Render("Device   "+selected.device))
		}
		if selected.detail != "" {
			details = append(details, wrap(ink.Render(clean(selected.detail)))...)
		}
	}
	if m.host != nil {
		for _, r := range projects {
			if r.busy && r.id != selected.id {
				details = append(details, wrap(green.Render(clean(r.name+"  "+r.detail)))...)
			}
		}
	}
	section := func(label, empty string, rows []row, slots int) {
		body = append(body, mauve.Render(label)+"  "+muted.Render(fmt.Sprint(len(rows))))
		if len(rows) == 0 {
			body = append(body, muted.Render("  "+empty))
			return
		}
		start := 0
		for i, r := range rows {
			if r.id == selected.id {
				start = max(0, i-slots+1)
				break
			}
		}
		for _, r := range rows[start:min(len(rows), start+slots)] {
			prefix := "  "
			style := ink
			if r.id == selected.id {
				prefix = "❯ "
				style = blue
			}
			state := r.state
			if !r.project {
				state += " · " + r.detail
			}
			if r.busy {
				state += " · running"
			}
			body = append(body, style.Render(prefix+clean(r.name))+"  "+muted.Render(state))
		}
	}
	slots := max(1, room-3-min(len(details), max(0, room/3)))
	if m.mode == "setup" {
		body = append(body, mauve.Render("Setup"))
		details = nil
		if m.invite != "" {
			body = append(body, wrap(m.invite)...)
		}
		if m.client != nil {
			body = append(body, ink.Render(m.client.cfg.Name), muted.Render("Device fingerprint"))
			body = append(body, wrap(m.identity)...)
		} else if selected.id != "" && !selected.project {
			body = append(body, ink.Render(selected.name), muted.Render("Device fingerprint"))
			body = append(body, wrap(selected.id)...)
		} else {
			body = append(body, wrap("Select a device to inspect its fingerprint.")...)
		}
	} else if m.host != nil {
		slots = max(2, slots-3)
		ds := min(max(1, len(devices)), max(1, slots/2))
		ps := min(max(1, len(projects)), slots-ds)
		ds = min(max(1, len(devices)), slots-ps)
		section("Devices", "Waiting for a device to pair…", devices, ds)
		if room >= 9 {
			body = append(body, "")
		}
		section("Projects", "No project requests", projects, ps)
	} else {
		section("Projects", "No projects yet", projects, slots)
	}
	if len(details) > 0 && len(body) < room {
		body = append(body, "")
		body = append(body, details...)
	}
	if len(body) > room {
		body = body[:room]
	}
	for len(body) < room {
		body = append(body, "")
	}
	lines := append(body, footer...)
	for i, s := range lines {
		lines[i] = ansi.Truncate(s, width, "…")
	}
	return strings.Join(lines, "\n")
}
