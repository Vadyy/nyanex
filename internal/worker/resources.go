package worker

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The receiver holds the other end for the lifetime of the attachment. An EOF also
// stops QEMU when the receiver is killed without running its shutdown hooks.
func Supervise(socket string, args []string) error {
	lease, err := net.DialTimeout("unix", socket, 3*time.Second)
	if err != nil {
		return err
	}
	defer lease.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { io.Copy(io.Discard, lease); cancel() }()
	if err = verifyLimits(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "qemu-system-x86_64", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=C"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return cmd.Run()
}
func verifyLimits() error {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return err
	}
	for _, l := range strings.Split(string(data), "\n") {
		if cg, ok := strings.CutPrefix(l, "0::"); ok {
			dir := filepath.Join("/sys/fs/cgroup", cg)
			for file, limit := range map[string]int64{"memory.max": 1856 << 20, "memory.swap.max": 0, "pids.max": 64} {
				raw, e := os.ReadFile(filepath.Join(dir, file))
				if e != nil {
					return e
				}
				v, e := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
				if e != nil || v < 0 || v > limit {
					return fmt.Errorf("required %s cap is unavailable", file)
				}
			}
			raw, e := os.ReadFile(filepath.Join(dir, "cpu.max"))
			if e != nil {
				return e
			}
			var quota, period int64
			if _, e = fmt.Sscan(string(raw), &quota, &period); e != nil || period <= 0 || quota <= 0 || quota > period {
				return fmt.Errorf("required CPU cap is unavailable")
			}
			return nil
		}
	}
	return fmt.Errorf("worker requires cgroup v2")
}

func sampleUsage(ctx context.Context, unit, disk string, emit func(Event)) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var dir string
	var previousCPU int64
	var previousTime time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if dir == "" {
				b, e := exec.CommandContext(ctx, "systemctl", "--user", "show", unit+".service", "-p", "ControlGroup", "--value").Output()
				cg := strings.TrimSpace(string(b))
				if e != nil || cg == "" || cg == "/" {
					continue
				}
				dir = filepath.Join("/sys/fs/cgroup", cg)
			}
			mem, e := os.ReadFile(filepath.Join(dir, "memory.current"))
			if e != nil {
				continue
			}
			memory, e := strconv.ParseInt(strings.TrimSpace(string(mem)), 10, 64)
			if e != nil {
				continue
			}
			raw, e := os.ReadFile(filepath.Join(dir, "cpu.stat"))
			if e != nil {
				continue
			}
			var cpu int64
			if _, e = fmt.Sscanf(string(raw), "usage_usec %d", &cpu); e != nil {
				continue
			}
			percent := "sampling"
			if !previousTime.IsZero() {
				percent = fmt.Sprintf("%.0f%%", 100*float64(cpu-previousCPU)/float64(now.Sub(previousTime).Microseconds()))
			}
			previousTime = now
			previousCPU = cpu
			var stat syscall.Stat_t
			if syscall.Stat(disk, &stat) != nil {
				continue
			}
			emit(Event{"usage", fmt.Sprintf("CPU %s / 100%%  ·  RAM %d / 1856 MiB  ·  disk %d MiB allocated (8 GiB virtual)", percent, memory>>20, (stat.Blocks*512)>>20)})
		}
	}
}
