package worker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/creack/pty"
	"github.com/hashicorp/yamux"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

type Event struct{ Kind, Text string }

const MaxImageBytes = 8 << 20

type Input struct {
	ImagePath  string `json:",omitempty"`
	Data       []byte
	Rows, Cols uint16
	Stop       bool
	Clipboard  bool `json:",omitempty"`
}

func (i Input) Valid() bool {
	return i.ImagePath == "" && len(i.Data) <= 8192 && ((i.Rows == 0 && i.Cols == 0) || (i.Rows > 0 && i.Cols > 0 && i.Rows <= 500 && i.Cols <= 1000))
}

type request struct {
	Session string
	Claude  bool
	Chat    bool
}

const port = "/dev/virtio-ports/org.nyanex.worker"
const guestHome = "/home/nyanex"

func Guest() error {
	if os.Geteuid() == 0 {
		return errors.New("guest worker requires an unprivileged user")
	}
	f, err := os.OpenFile(port, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	mux, err := yamux.Client(f, muxConfig())
	if err != nil {
		return err
	}
	terminal, err := mux.Open()
	if err != nil {
		return err
	}
	defer terminal.Close()
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer local.Close()
	go bridgeInference(local, mux)
	enc, dec := json.NewEncoder(terminal), json.NewDecoder(terminal)
	if err = enc.Encode(Event{Kind: "ready"}); err != nil {
		return err
	}
	var r request
	if err = dec.Decode(&r); err != nil {
		return err
	}
	if err = os.Chdir("/work"); err != nil {
		return err
	}
	if r.Chat {
		err = projectShell("http://"+local.Addr().String(), dec, enc)
	} else {
		err = nativeTerminal(r, "http://"+local.Addr().String(), dec, enc)
	}
	if err != nil {
		return enc.Encode(Event{"error", err.Error()})
	}
	if err = sendReview(enc); err != nil {
		return enc.Encode(Event{"error", err.Error()})
	}
	syscall.Sync()
	return enc.Encode(Event{Kind: "done"})
}
func claudeProfile() error {
	// The account lives on the receiver. The first-run login wizard would try
	// to contact auth endpoints which are deliberately outside this guest.
	profile, createErr := os.OpenFile("/home/nyanex/.claude.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if createErr == nil {
		_, e := profile.WriteString(`{"hasCompletedOnboarding":true,"theme":"dark","projects":{"/work":{"hasTrustDialogAccepted":true}}}`)
		ce := profile.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
	} else if !os.IsExist(createErr) {
		return createErr
	}
	return nil
}

func guestCommand(ctx context.Context, r request, baseURL, clipDir, home, work string) (*exec.Cmd, error) {
	env := []string{"NYANEX_CLIPBOARD_DIR=" + clipDir, "HOME=" + home, "USER=nyanex", "SHELL=/bin/bash", "PATH=/mnt/bin:/mnt/codex/codex-resources:/mnt/codex/codex-path:/usr/local/bin:/usr/bin:/bin", "TERM=xterm-256color", "COLORTERM=truecolor", "LANG=C.UTF-8", "HTTPS_PROXY=" + baseURL, "https_proxy=" + baseURL, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost"}
	if r.Claude {
		if err := claudeProfile(); err != nil {
			return nil, err
		}
		args := []string{"--setting-sources", "project,local", "--strict-mcp-config", "--permission-mode", "manual", "--tools", "Read,Write,Edit,Glob,Grep,Bash,Skill"}
		// Resume only when a previous CLI transcript exists on this project disk.
		if files, _ := filepath.Glob("/home/nyanex/.claude/projects/-work/*.jsonl"); len(files) > 0 {
			args = append(args, "--continue")
		}

		cmd := exec.CommandContext(ctx, "/mnt/claude", args...)
		cmd.Env = append(env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "ANTHROPIC_BASE_URL="+baseURL, "CLAUDE_CODE_OAUTH_TOKEN="+r.Session)
		return cmd, nil
	}
	dir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	config := fmt.Sprintf(`model_provider = "nyanex"
model = "gpt-6.1-sol"
approval_policy = "on-request"
sandbox_mode = "workspace-write"
check_for_update_on_startup = false
web_search = "disabled"
cli_auth_credentials_store = "ephemeral"
[analytics]
enabled = false
[feedback]
enabled = false
[projects.%q]
trust_level = "trusted"
[model_providers.nyanex]
name = "Nyanex"
base_url = %q
env_key = "NYANEX_SESSION"
wire_api = "responses"
requires_openai_auth = false
supports_websockets = false
`, work, baseURL+"/v1")
	// Replace the managed config atomically as the loopback port changes on boot.
	tmp, err := os.CreateTemp(dir, ".config-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(config)
	ce := tmp.Close()
	if err != nil {
		return nil, err
	}
	if ce != nil {
		return nil, ce
	}
	if err = os.Rename(tmp.Name(), filepath.Join(dir, "config.toml")); err != nil {
		return nil, err
	}
	var args []string
	if files, _ := filepath.Glob(filepath.Join(dir, "sessions", "*", "*", "*", "rollout-*.jsonl")); len(files) > 0 {
		args = []string{"resume", "--last"}
	}
	cmd := exec.CommandContext(ctx, "/mnt/codex/bin/codex", args...)
	cmd.Env = append(env, "CODEX_HOME="+dir, "NYANEX_SESSION="+r.Session)
	return cmd, nil
}

func nativeTerminal(r request, baseURL string, dec *json.Decoder, enc *json.Encoder) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clipDir, err := os.MkdirTemp("/dev/shm", "nyanex-clipboard-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(clipDir)
	cmd, err := guestCommand(ctx, r, baseURL, clipDir, guestHome, "/work")
	if err != nil {
		return err
	}
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		return err
	}
	defer tty.Close()
	var frameMu sync.Mutex
	sendFrame := func(kind string, data []byte) error {
		frameMu.Lock()
		defer frameMu.Unlock()
		return enc.Encode(struct {
			Kind string
			Data []byte
		}{kind, data})
	}
	// The port is local to this VM. JSON byte slices preserve split UTF-8/CSI frames.
	go func() {
		for {
			var in Input
			if e := dec.Decode(&in); e != nil || !in.Valid() || in.Stop {
				cancel()
				return
			}
			if in.Clipboard {
				var data []byte
				f, err := os.OpenFile(filepath.Join(clipDir, "text"), os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
				if err == nil {
					if st, e := f.Stat(); e == nil && st.Mode().IsRegular() {
						data, _ = io.ReadAll(io.LimitReader(f, 8192))
					}
					f.Close()
				}
				if err := sendFrame("clipboard", data); err != nil {
					cancel()
					return
				}
			}
			if in.Rows > 0 {
				pty.Setsize(tty, &pty.Winsize{Rows: in.Rows, Cols: in.Cols})
			}
			if len(in.Data) > 0 {
				if _, e := tty.Write(in.Data); e != nil {
					return
				}
			}
		}
	}()
	var out sync.WaitGroup
	out.Add(1)
	go func() {
		defer out.Done()
		buf := make([]byte, 8192)
		for {
			n, e := tty.Read(buf)
			if n > 0 {
				if er := sendFrame("tty", buf[:n]); er != nil {
					cancel()
					return
				}
			}
			if e != nil {
				return
			}
		}
	}()
	err = cmd.Wait()
	out.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// New projects start empty. Produce a bounded, inert review of their text files.
func sendReview(enc *json.Encoder) error {
	const limit = 256 << 10
	var out strings.Builder
	count := 0
	err := filepath.WalkDir("/work", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "/work" {
			return nil
		}
		count++
		if count > 2048 {
			return errReviewLimit
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel("/work", path)
		if err != nil {
			return err
		}
		fmt.Fprintf(&out, "\n── %q ──\n", rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			out.WriteString("[special file omitted]\n")
			return nil
		}
		if info.Size() > int64(limit-out.Len()) {
			return errReviewLimit
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(f, int64(limit-out.Len())+1))
		f.Close()
		if err != nil {
			return err
		}
		if utf8.Valid(b) && !strings.ContainsRune(string(b), 0) {
			out.Write(b)
			out.WriteByte('\n')
		} else {
			out.WriteString("[binary file omitted]\n")
		}
		if out.Len() > limit {
			return errReviewLimit
		}
		return nil
	})
	if errors.Is(err, errReviewLimit) {
		return enc.Encode(Event{"review", "Review exceeds 256 KiB or 2048 entries. Files remain on the project disk."})
	}
	if err != nil {
		return err
	}
	return enc.Encode(Event{"review", out.String()})
}

var errReviewLimit = errors.New("review limit")

func muxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	cfg.AcceptBacklog = 8
	cfg.LogOutput = io.Discard
	return cfg
}

// Forward each local HTTP connection independently of terminal input/output.
func bridgeInference(local net.Listener, mux *yamux.Session) {
	slots := make(chan struct{}, 4)
	for {
		c, err := local.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			c.Close()
			continue
		}
		go func(c net.Conn) {
			defer func() { <-slots }()
			defer c.Close()
			stream, e := mux.OpenStream()
			if e != nil {
				return
			}
			defer stream.Close()
			go func() { io.Copy(stream, c); stream.Close() }()
			io.Copy(c, stream)
		}(c)
	}
}

// projectShell runs only in the unprivileged guest. Stop also cancels a
// foreground process group, so disconnect needn't wait for a command timeout.
func projectShell(proxy string, dec *json.Decoder, enc *json.Encoder) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmds := make(chan Input)
	go func() {
		defer cancel()
		for {
			var i Input
			if dec.Decode(&i) != nil || i.Stop || len(i.Data) > 64<<10 {
				return
			}
			select {
			case cmds <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case req := <-cmds:
			if req.ImagePath != "" {
				data, err := readGuestImage(req.ImagePath)
				if err != nil {
					err = enc.Encode(Event{"shell", err.Error()})
				} else {
					err = enc.Encode(Event{"image", base64.StdEncoding.EncodeToString(data)})
				}
				if err != nil {
					return err
				}
				continue
			}
			command := string(req.Data)
			run, stop := context.WithTimeout(ctx, 2*time.Minute)
			cmd := exec.CommandContext(run, "/bin/bash", "-c", command)
			cmd.Env = []string{"HOME=" + guestHome, "USER=nyanex", "LANG=C.UTF-8", "PATH=/mnt/bin:/mnt/codex/codex-path:/usr/local/bin:/usr/bin:/bin", "HTTPS_PROXY=" + proxy, "https_proxy=" + proxy}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			cmd.WaitDelay = time.Second
			var out limitedOutput
			cmd.Stdout = &out
			cmd.Stderr = &out
			err := cmd.Run()
			if run.Err() != nil {
				err = run.Err()
			}
			stop()
			status := "exit 0"
			if err != nil {
				status = err.Error()
			}
			if out.truncated {
				status += " (output truncated)"
			}
			if err := enc.Encode(Event{"shell", status + "\n" + out.String()}); err != nil {
				return err
			}
		}
	}
}

type limitedOutput struct {
	strings.Builder
	truncated bool
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if left := 32768 - b.Len(); n > left {
		p = p[:left]
		b.truncated = true
	}
	b.Builder.Write(p)
	return n, nil
}

// This runs in the guest only. Never interpret a model path on the receiver.
func readGuestImage(path string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join("/work", path)
	}
	path = filepath.Clean(path)
	for _, base := range []string{"/work", "/tmp"} {
		if rel, ok := strings.CutPrefix(path, base+"/"); ok {
			root, err := os.OpenRoot(base)
			if err != nil {
				break
			}
			defer root.Close()
			f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				break
			}
			defer f.Close()
			st, err := f.Stat()
			if err != nil || !st.Mode().IsRegular() {
				break
			}
			if st.Size() <= MaxImageBytes {
				data, err := io.ReadAll(io.LimitReader(f, MaxImageBytes+1))
				if err == nil && len(data) <= MaxImageBytes {
					return data, nil
				}
			}
			return nil, errors.New("Cannot read image. Limit is 8 MiB.")
		}
	}
	return nil, errors.New("Choose a readable image file in /work or /tmp.")
}
