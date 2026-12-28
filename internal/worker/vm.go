package worker

import (
	"bufio"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hashicorp/yamux"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed cloud-init.yaml
var cloudInit []byte

//go:embed xclip.sh
var clipboardTool []byte

//go:embed fetch-gh.sh
var fetchGH string

const ghVersion = "2.106.0"
const ghArchiveSHA256 = "a476449fa9625413c54a3734eded62e9e480e49f421ff08e7f3b3879c059a033"

func (v VM) githubCLI(ctx context.Context) (string, error) {
	path := filepath.Join(v.Dir, "gh-"+ghVersion)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	stage, err := os.MkdirTemp(v.Dir, ".github-cli-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	cmd := exec.CommandContext(ctx, "sh", "-c", fetchGH, "fetch-gh", ghVersion, stage, ghArchiveSHA256)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("install GitHub CLI for workers: %w %s", err, out)
	}
	return path, os.Rename(filepath.Join(stage, "gh"), path)
}

type VM struct {
	Dir         string
	Claude      bool
	Chat        bool // VM only supplies the project shell. No inference credentials.
	CodexAccess func() (string, error)
}

func (v VM) Name() string {
	if v.Claude {
		return "Claude Code"
	}
	if v.CodexAccess != nil {
		return "Codex CLI"
	}
	return "Codex"
}
func (v VM) access() (string, error) {
	if v.Claude {
		return accountAccess()
	}
	if v.CodexAccess == nil {
		return "", errors.New("run nyanex codex-login on the receiver")
	}
	return v.CodexAccess()
}

func copyFile(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	ce := out.Close()
	if err != nil {
		return err
	}
	return ce
}
func prerequisites() error {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return errors.New("the VM receiver currently requires Linux x86-64")
	}
	for _, name := range []string{"qemu-system-x86_64", "qemu-img", "systemd-run", "systemctl"} {
		if _, err := exec.LookPath(name); err != nil {
			return fmt.Errorf("receiver needs %s", name)
		}
	}
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("hardware virtualization: %w", err)
	}
	return f.Close()
}
func (v VM) Prepare(image string) error {
	if err := prerequisites(); err != nil {
		return err
	}
	target := filepath.Join(v.Dir, "image")
	if _, err := os.Stat(target); err == nil {
		return errors.New("a worker image is already prepared")
	}
	stage, err := os.MkdirTemp(v.Dir, ".prepare-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	base := filepath.Join(stage, "base.qcow2")
	if err = copyFile(base, image); err != nil {
		return err
	}
	data, err := exec.Command("qemu-img", "info", "-f", "qcow2", "--output=json", base).Output()
	if err != nil {
		return errors.New("expected a trusted, standalone Ubuntu cloud qcow2 image")
	}
	var info struct {
		Backing string `json:"backing-filename"`
		Size    int64  `json:"virtual-size"`
	}
	if err = json.Unmarshal(data, &info); err != nil || info.Backing != "" || info.Size > 8<<30 || info.Size < 1 {
		return errors.New("base must be standalone qcow2 with virtual size at most 8 GiB")
	}
	gh, err := v.githubCLI(context.Background())
	if err != nil {
		return err
	}
	tool, err := v.tool(context.Background())
	if err != nil {
		return err
	}
	if err = v.buildSeed(context.Background(), stage, gh, tool); err != nil {
		return err
	}
	return os.Rename(stage, target)
}

// Refresh replaces only the read-only tool CD. Existing project overlays
// continue to refer to the same immutable base disk.
func (v VM) Refresh() error { return v.updateSeed(context.Background(), true, func() {}) }

// Store the input digest in the ISO 9660 primary volume descriptor. The
// marker and the media are published together by one rename.
func seedDigest(self, agent string, paths ...string) (string, error) {
	sum := sha256.New()
	sum.Write([]byte(agent))
	for _, path := range append([]string{self}, paths...) {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		part := sha256.New()
		_, err = io.Copy(part, f)
		f.Close()
		if err != nil {
			return "", err
		}
		sum.Write(part.Sum(nil))
	}
	sum.Write(cloudInit)
	return fmt.Sprintf("NYANEX-%X", sum.Sum(nil)), nil
}
func currentSeed(path, digest string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var descriptor [2048]byte
	if _, err = f.ReadAt(descriptor[:], 16*2048); err != nil {
		return false
	}
	return descriptor[0] == 1 && string(descriptor[1:6]) == "CD001" && strings.TrimRight(string(descriptor[574:702]), " ") == digest
}
func (v VM) updateSeed(ctx context.Context, force bool, updating func()) error {
	target := filepath.Join(v.Dir, "image")
	if _, err := os.Stat(filepath.Join(target, "base.qcow2")); err != nil {
		return errors.New("prepare the worker image first")
	}
	lock, err := os.OpenFile(filepath.Join(v.Dir, "media.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("worker media update in progress: %w", err)
	}
	tool, err := v.tool(ctx)
	if err != nil {
		return err
	}
	gh, err := v.githubCLI(ctx)
	if err != nil {
		return err
	}
	digest, err := seedDigest("/proc/self/exe", v.Name(), tool, gh)
	if err != nil {
		return err
	}
	if !force && currentSeed(filepath.Join(target, "seed.iso"), digest) {
		return nil
	}
	updating()
	stage, err := os.MkdirTemp(v.Dir, ".refresh-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = v.buildSeed(ctx, stage, gh, tool); err != nil {
		return err
	}
	return os.Rename(filepath.Join(stage, "seed.iso"), filepath.Join(target, "seed.iso"))
}
func (v VM) buildSeed(ctx context.Context, stage, gh, tool string) error {
	source, err := os.MkdirTemp(stage, "seed-")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(source, "user-data"), cloudInit, 0600); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(source, "meta-data"), []byte("instance-id: nyanex-v2\nlocal-hostname: nyanex-worker\n"), 0600); err != nil {
		return err
	}
	if v.Claude {
		if err = copyFile(filepath.Join(source, "claude"), tool); err != nil {
			return err
		}
		tool = filepath.Join(source, "claude")
		if err = os.Chmod(tool, 0755); err != nil {
			return err
		}
	} else if err = installCodex(ctx, source, tool); err != nil {
		return err
	}
	if err = copyFile(filepath.Join(source, "nyanex"), "/proc/self/exe"); err != nil {
		return err
	}
	if err = os.Mkdir(filepath.Join(source, "bin"), 0755); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(source, "bin/xclip"), clipboardTool, 0755); err != nil {
		return err
	}
	if err = copyFile(filepath.Join(source, "bin/gh"), gh); err != nil {
		return err
	}
	for _, name := range []string{"nyanex", "bin/gh"} {
		if err = os.Chmod(filepath.Join(source, name), 0755); err != nil {
			return err
		}
	}
	iso := filepath.Join(stage, "seed.iso")
	digest, err := seedDigest(filepath.Join(source, "nyanex"), v.Name(), tool, filepath.Join(source, "bin/gh"))
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "xorriso", "-as", "mkisofs", "-quiet", "-r", "-J", "-V", "cidata", "-A", digest, "-o", iso, source)
	if out, e := cmd.CombinedOutput(); e != nil {
		return fmt.Errorf("build cloud-init ISO with xorriso: %w %s", e, out)
	}
	if err = os.RemoveAll(source); err != nil {
		return err
	}
	return nil
}

func (v VM) Ready() error {
	if err := prerequisites(); err != nil {
		return err
	}
	for _, file := range []string{"image/base.qcow2"} {
		if _, err := os.Stat(filepath.Join(v.Dir, file)); err != nil {
			return fmt.Errorf("worker setup incomplete (%s). See nyanex help", file)
		}
	}
	return nil
}

// QEMU option strings use two commas to quote a comma in a path.
func qpath(s string) string { return strings.ReplaceAll(s, ",", ",,") }
func (v VM) Run(ctx context.Context, id string, input <-chan Input, emit func(Event), output func([]byte) error) error {
	if err := v.Ready(); err != nil {
		return err
	}
	if !v.Chat {
		if _, err := v.access(); err != nil {
			return err
		}
	}
	if err := v.updateSeed(ctx, false, func() { emit(Event{"activity", "Updating project worker…"}) }); err != nil {
		return fmt.Errorf("worker update failed: %w. Reopen the project to retry", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var err error
	dir := filepath.Join(v.Dir, "projects", id)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	disk := filepath.Join(dir, "project.qcow2")
	if _, err = os.Stat(disk); errors.Is(err, os.ErrNotExist) {
		tmp, err := os.CreateTemp(dir, ".disk-")
		if err != nil {
			return err
		}
		tmp.Close()
		defer os.Remove(tmp.Name())
		if out, e := exec.CommandContext(ctx, "qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", filepath.Join(v.Dir, "image/base.qcow2"), tmp.Name(), "8G").CombinedOutput(); e != nil {
			return fmt.Errorf("create project disk: %w %s", e, out)
		}
		if err = os.Rename(tmp.Name(), disk); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	sockDir, err := os.MkdirTemp("", "nyanex-vm-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(sockDir)
	sock := filepath.Join(sockDir, "worker.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return err
	}
	defer l.Close()
	vmCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	interactive := make(chan struct{})
	endLease := context.AfterFunc(ctx, func() {
		select {
		case <-interactive:
			select {
			case <-time.After(8 * time.Second):
			case <-vmCtx.Done():
			}
		default:
		}
		cancel()
	})
	defer endLease()
	defer cancel()
	qargs := []string{"-machine", "pc,accel=kvm", "-cpu", "host", "-m", "1280", "-smp", "1", "-no-reboot", "-nodefaults", "-display", "none", "-monitor", "none", "-serial", "stdio",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		"-drive", "if=virtio,format=qcow2,file=" + qpath(disk), "-drive", "if=ide,index=2,media=cdrom,readonly=on,file=" + qpath(filepath.Join(v.Dir, "image/seed.iso")),
		"-netdev", "user,id=net0,restrict=on,ipv6=off", "-device", "virtio-net-pci,netdev=net0",
		"-device", "virtio-serial-pci", "-chardev", "socket,id=work,path=" + qpath(sock), "-device", "virtserialport,chardev=work,name=org.nyanex.worker"}
	unit := "nyanex-worker-" + id
	self, err := os.Executable()
	if err != nil {
		return err
	}
	life := filepath.Join(sockDir, "host.sock")
	lease, err := net.Listen("unix", life)
	if err != nil {
		return err
	}
	defer lease.Close()
	go func() {
		c, e := lease.Accept()
		if e == nil {
			<-vmCtx.Done()
			c.Close()
		}
	}()
	opts := []string{"--user", "--quiet", "--wait", "--pipe", "--collect", "--service-type=exec", "--unit=" + unit,
		"-p", "CPUQuota=100%", "-p", "MemoryMax=1856M", "-p", "MemorySwapMax=0", "-p", "TasksMax=64", "-p", "KillMode=control-group", "-p", "NoNewPrivileges=yes",
		"-p", "ProtectSystem=strict", "-p", "ProtectHome=tmpfs",
		"-p", "BindReadOnlyPaths=" + strconv.Quote(self) + " " + strconv.Quote(filepath.Join(v.Dir, "image")) + " " + strconv.Quote(sockDir),
		"-p", "BindPaths=" + strconv.Quote(dir), "-p", "PrivateTmp=yes",
		"-p", "ProtectKernelTunables=yes", "-p", "ProtectControlGroups=yes", "-p", "RestrictSUIDSGID=yes",
		"--", self, "vm-exec", life}
	cmd := exec.Command("systemd-run", append(opts, qargs...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	log, err := os.OpenFile(filepath.Join(dir, "boot.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	bootLog := &limitedLog{w: log, remaining: 128 << 10}
	cmd.Stdout, cmd.Stderr = bootLog, bootLog
	if err = cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(exited); l.Close() }()
	defer func() {
		cancel()
		lease.Close()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			<-exited
		}
	}()
	go sampleUsage(vmCtx, unit, disk, emit)
	stop := context.AfterFunc(vmCtx, func() { l.Close() })
	defer stop()
	l.SetDeadline(time.Now().Add(30 * time.Second))
	conn, err := l.AcceptUnix()
	if err != nil {
		return errors.New("VM failed to start. Inspect the project's boot.log on the host")
	}
	defer conn.Close()
	stopConn := context.AfterFunc(vmCtx, func() { conn.Close() })
	defer stopConn()
	conn.SetDeadline(time.Now().Add(3 * time.Minute))
	mux, err := yamux.Server(conn, muxConfig())
	if err != nil {
		return err
	}
	defer mux.Close()
	terminal, err := mux.AcceptStreamWithContext(vmCtx)
	if err != nil {
		return fmt.Errorf("guest terminal channel: %w", err)
	}
	defer terminal.Close()
	session, stopGateway, err := v.serveGateway(ctx, mux)
	if err != nil {
		return err
	}
	defer stopGateway()
	scan := bufio.NewScanner(terminal)
	limit := 2 << 20
	if v.Chat {
		limit = 12 << 20
	}
	scan.Buffer(make([]byte, 8192), limit)
	type frame struct {
		Event
		Data []byte
	}
	next := func() (frame, error) {
		var e frame
		if !scan.Scan() {
			if err := scan.Err(); err != nil {
				return e, err
			}
			return e, io.ErrUnexpectedEOF
		}
		err := json.Unmarshal(scan.Bytes(), &e)
		return e, err
	}
	e, err := next()
	if err != nil || e.Kind != "ready" {
		return fmt.Errorf("guest did not become ready (check cloud image and KVM): %v", err)
	}
	conn.SetDeadline(time.Time{})
	enc := json.NewEncoder(terminal)
	if err = enc.Encode(request{Session: session, Claude: v.Claude, Chat: v.Chat}); err != nil {
		return err
	}
	close(interactive)
	go func() {
		for {
			select {
			case <-ctx.Done():
				enc.Encode(Input{Stop: true})
				return
			case <-vmCtx.Done():
				return
			case in := <-input:
				if err := enc.Encode(in); err != nil {
					conn.Close()
					return
				}
			}
		}
	}()
	if v.Chat {
		emit(Event{"activity", "Project VM ready"})
	} else {
		emit(Event{"activity", v.Name() + " terminal"})
	}
	for {
		e, err = next()
		if err != nil {
			return fmt.Errorf("worker disconnected: %w", err)
		}
		switch e.Kind {
		case "image":
			if !v.Chat || len(e.Text) > (MaxImageBytes+2)/3*4 {
				return errors.New("invalid image result")
			}
			emit(e.Event)
		case "shell":
			if !v.Chat || len(e.Text) > 128<<10 {
				return errors.New("invalid shell result")
			}
			emit(e.Event)
		case "tty":
			if len(e.Data) > 8192 {
				return errors.New("oversized terminal frame")
			}
			if ctx.Err() == nil {
				if err = output(e.Data); err != nil && ctx.Err() == nil {
					return err
				}
			}
		case "clipboard":
			if len(e.Data) > 8192 {
				return errors.New("oversized clipboard frame")
			}
			emit(Event{"clipboard", string(e.Data)})
		case "review":
			if len(e.Text) > 300<<10 {
				return errors.New("oversized project review")
			}
			if err = writeReview(dir, e.Text); err != nil {
				return err
			}
		case "error":
			return errors.New(e.Text)
		case "done":
			select {
			case <-exited:
				return waitErr
			case <-vmCtx.Done():
				return vmCtx.Err()
			case <-time.After(40 * time.Second):
				return errors.New("guest did not shut down cleanly")
			}
		default:
			return errors.New("unexpected worker event")
		}
	}
}
func writeReview(dir, s string) error {
	f, err := os.CreateTemp(dir, ".review-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(s)
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), filepath.Join(dir, "review.txt"))
}

// stdout and stderr share one os/exec pipe. Keep draining it after the log is full.
type limitedLog struct {
	w         io.Writer
	remaining int
}

func (l *limitedLog) Write(b []byte) (int, error) {
	n := min(len(b), l.remaining)
	if n > 0 {
		count, e := l.w.Write(b[:n])
		l.remaining -= count
		if e != nil {
			return count, e
		}
		if count != n {
			return count, io.ErrShortWrite
		}
	}
	return len(b), nil
}
