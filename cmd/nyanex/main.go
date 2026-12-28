package main

import (
	"bufio"
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"nyanex/internal/worker"
)

//go:embed setup-worker.sh
var setupWorker string

const help = ` /ᐠ. .ᐟ\  nyanex

Receiver
  nyanex publish NUMBER FILE  Sign and offer a standalone client release
  nyanex init                 Create host identity and WireGuard profile
  nyanex add-peer IP PUBKEY    Enroll a WireGuard peer on the host
  nyanex codex-login          Sign in with Codex (legacy grant in plan mode)
  nyanex codex-logout         Disconnect the legacy Nyanex plan grant
  nyanex setup-worker         Install prerequisites and prepare the verified VM image
  nyanex prepare IMAGE        Prepare a trusted Ubuntu amd64 cloud qcow2 and worker tools
  nyanex refresh              Update the worker CD from Nyanex and the selected CLI
  nyanex host --zerotier [ID]  Select a joined private ZeroTier network
  nyanex host                 Start the server over ZeroTier (default)
  nyanex host --wireguard     Start the server over WireGuard
  nyanex review PROJECT_ID    Read the last text-file review from a clean terminal exit

Client
  nyanex                      Launch the GPUI desktop client
  nyanex setup                Guided ZeroTier pairing (default)
  nyanex setup --wireguard    Guided WireGuard pairing
  nyanex doctor               Test route, TCP, receiver identity and approval
  nyanex connect              Open projects and attach to the receiver CLI

For a same-PC trial use nyanex host --local and nyanex setup --local.
Run codex login on the receiver. NYANEX_AGENT=plan enables the legacy terminal.
To use Claude Code, set NYANEX_AGENT=claude on the receiver. See docs/guide.md.`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "nyanex:", clean(err.Error()))
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) == 0 {
		args = []string{"gui"}
	}
	if args[0] == "--version" {
		fmt.Printf("nyanex build %d\n", version())
		return nil
	}
	if args[0] == "help" || args[0] == "--help" {
		fmt.Println(help)
		return nil
	}
	if args[0] == "guest" && len(args) == 1 {
		return worker.Guest()
	}
	if args[0] == "vm-exec" && len(args) > 2 {
		return worker.Supervise(args[1], args[2:])
	}
	role := "host"
	switch args[0] {
	case "setup", "doctor", "connect", "attach", "desktop-bridge", "gui":
		role = "client"
	}
	dir, err := configDir(role)
	if err != nil {
		return err
	}
	vm := worker.VM{Dir: dir}
	switch args[0] {
	case "gui":
		self, err := os.Executable()
		if err != nil {
			return err
		}
		if len(desktopBundle) > 0 {
			return runBundle(self, desktopBundle)
		}
		gui := filepath.Join(filepath.Dir(self), "nyanex-gui")
		if _, err = os.Stat(gui); err != nil {
			return errors.New("install nyanex-gui beside nyanex or use nyanex connect for legacy terminals")
		}
		return syscall.Exec(gui, []string{gui}, os.Environ())
	case "desktop-bridge":
		if err := desktop(dir, len(args) == 2 && args[1] == "--setup"); err != nil {
			json.NewEncoder(os.Stdout).Encode(object{"kind": "closed", "text": err.Error()})
		}
		return nil
	case "codex-login", "codex-logout":
		if len(args) != 1 || os.Geteuid() == 0 {
			return errors.New("run the sign-in command as your normal receiver user without arguments")
		}
		if args[0] == "codex-login" && os.Getenv("NYANEX_AGENT") != "plan" {
			cmd := exec.Command("codex", "login")
			cmd.Stdin = os.Stdin
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			return cmd.Run()
		}
		return planLogin(dir, args[0] == "codex-logout")
	case "host", "prepare", "refresh", "setup-worker":
		switch os.Getenv("NYANEX_AGENT") {
		case "", "codex":
		case "plan":
			vm.CodexAccess = planAccess(dir, planHTTP)
		case "claude":
			vm.Claude = true
		default:
			return errors.New("NYANEX_AGENT must be codex, plan or claude")
		}
	}
	local := len(args) == 2 && args[1] == "--local"
	zt := len(args) == 1 || args[1] == "--zerotier"
	wire := len(args) == 2 && args[1] == "--wireguard"
	switch args[0] {
	case "publish":
		if len(args) == 3 {
			return publish(dir, args[1], args[2])
		}
	case "init":
		if len(args) == 1 {
			return hostWire(dir, "", "")
		}
	case "add-peer":
		if len(args) == 3 {
			return hostWire(dir, args[1], args[2])
		}
	case "refresh":
		if len(args) == 1 {
			if e := vm.Refresh(); e != nil {
				return e
			}
			fmt.Println("Worker CD updated.")
			return nil
		}
	case "setup-worker":
		if len(args) == 1 {
			if os.Geteuid() == 0 {
				return errors.New("start setup as your normal receiver user")
			}
			unlock, e := lock(dir, "worker-setup.lock")
			if e != nil {
				return e
			}
			defer unlock()
			if vm.Ready() == nil {
				fmt.Println("Worker is ready.")
				return nil
			}
			self, e := os.Executable()
			if e != nil {
				return e
			}
			cmd := exec.Command("bash", "-c", setupWorker, "nyanex-setup", self)
			cmd.Stdin = os.Stdin
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			return cmd.Run()
		}
	case "prepare":
		if len(args) == 2 {
			if os.Geteuid() == 0 {
				return errors.New("prepare and run as your own unprivileged user")
			}
			if err = vm.Prepare(args[1]); err == nil {
				fmt.Println("Worker image ready. Start nyanex host.")
			}
			return err
		}
	case "setup":
		if (zt && len(args) <= 2) || local || wire {
			return setup(dir, local, zt)
		}
	case "host":
		if zt && len(args) <= 3 {
			ns, e := networks()
			if e != nil {
				return e
			}
			id := ""
			if len(args) == 3 {
				id = args[2]
			}
			n, e := chooseZT(ns, id, bufio.NewScanner(os.Stdin))
			if e != nil {
				return e
			}
			return host(dir, false, vm, &n)
		}
		if local || wire {
			return host(dir, local, vm, nil)
		}
	case "review":
		if len(args) == 2 && len(args[1]) == 32 {
			for _, r := range args[1] {
				if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
					return errors.New("invalid project ID")
				}
			}
			b, e := os.ReadFile(filepath.Join(dir, "projects", args[1], "review.txt"))
			if e != nil {
				return e
			}
			fmt.Print(clean(string(b)))
			return nil
		}
	case "connect", "doctor", "attach":
		if args[0] == "connect" && len(args) == 1 {
			if _, e := os.Stat(filepath.Join(dir, "connection.json")); errors.Is(e, os.ErrNotExist) {
				if e = setup(dir, false, true); e != nil {
					return e
				}
			} else if e != nil {
				return e
			}
		}
		c, e := client(dir)
		if e != nil {
			return e
		}
		if args[0] == "doctor" {
			return c.doctor()
		}
		if e = c.checkNetwork(false); e != nil {
			return e
		}
		if args[0] == "attach" && len(args) == 2 {
			return c.terminal(args[1])
		}
		if args[0] == "connect" && len(args) == 1 {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			model, e := tea.NewProgram(panel{client: c, identity: c.id, deviceState: "connecting", updateCtx: ctx, clientDir: dir}, tea.WithAltScreen()).Run()
			cancel()
			if e == nil {
				if m, ok := model.(panel); ok && m.restart && m.update != nil {
					return installAndRestart(*m.update, c, dir)
				}
			}
			return e
		}
	}
	return errors.New("unknown command or arguments. Run nyanex help")
}
func host(dir string, local bool, vm worker.VM, zt *ztNetwork) error {
	if os.Geteuid() == 0 {
		return errors.New("start the receiver as your unprivileged user")
	}
	unlock, e := lock(dir, "receiver.lock")
	if e != nil {
		return e
	}
	defer unlock()
	cert, pin, e := identity(dir)
	if e != nil {
		return e
	}
	hub, e := openHub(dir, vm)
	if e != nil {
		return e
	}
	addr := hostAddr
	lc := net.ListenConfig{}
	if local {
		addr = localAddr
	} else if zt != nil {
		ip, e := ztInterface(*zt)
		if e != nil {
			return e
		}
		addr = net.JoinHostPort(ip, "7443")
		lc.Control = bindDevice(zt.PortDeviceName)
	} else {
		if e = wgInterface(); e != nil {
			return e
		}
		lc.Control = bindDevice(wgName)
	}

	ln, e := lc.Listen(context.Background(), "tcp4", addr)
	if e != nil {
		return fmt.Errorf("listen on %s: %w", addr, e)
	}
	srv := &http.Server{Handler: hub, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	ln = tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert, SessionTicketsDisabled: true})
	m := panel{host: hub, agent: vm.Name()}
	if !vm.Claude && vm.CodexAccess != nil {
		var a registrationRecord
		if load(filepath.Join(dir, "chatgpt.json"), &a) != nil || !a.Grant.authorized() {
			m.notice = "Press l to connect Nyanex to your ChatGPT plan."
		}
	}
	if zt != nil {
		m.invite = fmt.Sprintf("ZeroTier network  %s\nServer address  %s\nServer fingerprint  %s", zt.ID, addr, pin)
	}
	if e = vm.Ready(); e != nil {
		m.workerState = e.Error()
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	done := make(chan error, 1)
	go func() { err := srv.Serve(ln); done <- err; cancel() }()
	_, e = tea.NewProgram(m, tea.WithContext(ctx), tea.WithAltScreen()).Run()
	srv.Close()
	hub.shutdown()
	serveErr := <-done
	if !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	if errors.Is(e, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return e
}
