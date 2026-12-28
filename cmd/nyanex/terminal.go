package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
	"golang.org/x/term"
	"nyanex/internal/worker"
)

const clipboardPrefix = "\x00clipboard "

// Permit drawing, SGR, scrolling and a small set of terminal modes. Discard
// clipboard, title, hyperlinks, control strings, terminal queries and C1 bytes.
type screenFilter struct {
	state   byte
	seq     []byte
	partial []byte
}

func (f *screenFilter) write(b []byte) []byte {
	var out bytes.Buffer
	data := append(f.partial, b...)
	f.partial = nil
	for len(data) > 0 {
		c := data[0]
		if f.state == 0 && c >= 128 {
			if !utf8.FullRune(data) {
				f.partial = append([]byte(nil), data...)
				break
			}
			r, n := utf8.DecodeRune(data)
			data = data[n:]
			if r != utf8.RuneError && !unicode.IsControl(r) {
				out.WriteRune(r)
			}
			continue
		}
		data = data[1:]
		switch f.state {
		case 0:
			switch {
			case c == 27:
				f.state = 1
			case c >= 32 && c < 127 || c == '\r' || c == '\n' || c == '\t' || c == 8:
				out.WriteByte(c)
			}
		case 1:
			switch c {
			case '[':
				f.state = 2
				f.seq = f.seq[:0]
			case ']', 'P', '_', '^', 'X':
				f.state = 3
			case '7', '8':
				out.WriteByte(27)
				out.WriteByte(c)
				f.state = 0
			case '(', ')':
				f.state = 5
			default:
				f.state = 0
			}
		case 2:
			if c >= 0x40 && c <= 0x7e {
				if safeCSI(string(f.seq), c) {
					out.WriteString("\x1b[")
					out.Write(f.seq)
					out.WriteByte(c)
				}
				f.state = 0
			} else if len(f.seq) >= 96 {
				f.state = 6
			} else {
				f.seq = append(f.seq, c)
			}
		case 3:
			if c == 7 {
				f.state = 0
			} else if c == 27 {
				f.state = 4
			}
		case 4:
			if c == '\\' || c == 7 {
				f.state = 0
			} else if c != 27 {
				f.state = 3
			}
		case 5:
			f.state = 0
		case 6:
			if c >= 0x40 && c <= 0x7e {
				f.state = 0
			}
		}
	}
	return out.Bytes()
}
func safeCSI(params string, final byte) bool {
	if final == 'h' || final == 'l' {
		switch params {
		case "?25", "?1049", "?2004", "?7", "?1":
			return true
		}
		return false
	}
	if !strings.ContainsRune("ABCDEFGHJKLMPSTXdfmrus", rune(final)) {
		return false
	}
	for _, r := range params {
		if !(r >= '0' && r <= '9' || r == ';' || r == ':') {
			return false
		}
	}
	return true
}
func (c *Client) terminal(id string) error {
	if len(id) != 32 {
		return errors.New("invalid project ID")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("attach requires an interactive terminal")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, "wss://"+c.cfg.Address+"/v1/terminal?project="+id, &websocket.DialOptions{HTTPClient: c.http})
	if err != nil {
		if resp != nil {
			return fmt.Errorf("attach refused (HTTP %d). Check project approval and whether another VM is open", resp.StatusCode)
		}
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(16384)
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer func() { fmt.Fprint(os.Stdout, "\x1b[0m\x1b[?2004l\x1b[?1049l\x1b[?25h\r\n"); term.Restore(fd, old) }()
	fmt.Print(" /ᐠ. .ᐟ\\  Opening project VM…   Ctrl+] returns to projects. Ctrl+\\ copies the VM clipboard.\r\n")
	send := func(in worker.Input) error {
		b, e := json.Marshal(in)
		if e != nil {
			return e
		}
		wctx, stop := context.WithTimeout(ctx, 4*time.Second)
		defer stop()
		return ws.Write(wctx, websocket.MessageText, b)
	}
	resize := func() {
		w, h, e := term.GetSize(fd)
		if e == nil && w > 0 && h > 0 {
			send(worker.Input{Rows: uint16(min(h, 500)), Cols: uint16(min(w, 1000))})
		}
	}
	resize()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGWINCH)
	defer signal.Stop(sig)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-sig:
				resize()
			}
		}
	}()
	var requested atomic.Bool
	go func() {
		buf := make([]byte, 8192)
		for {
			n, e := os.Stdin.Read(buf)
			if e != nil || bytes.Contains(buf[:n], []byte{29}) {
				cancel()
				return
			}
			if n == 1 && buf[0] == 28 {
				requested.Store(true)
				if send(worker.Input{Clipboard: true}) != nil {
					cancel()
					return
				}
				continue
			}
			if send(worker.Input{Data: buf[:n]}) != nil {
				cancel()
				return
			}
		}
	}()
	var filter screenFilter
	for {
		typ, b, e := ws.Read(ctx)
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("session disconnected: %w", e)
		}
		if typ == websocket.MessageText {
			if payload, ok := strings.CutPrefix(string(b), clipboardPrefix); ok {
				if requested.Swap(false) {
					data, err := base64.StdEncoding.DecodeString(payload)
					if err == nil && len(data) > 0 && len(data) <= 8192 {
						fmt.Fprintf(os.Stdout, "\x1b]52;c;%s\x07", base64.StdEncoding.EncodeToString(data))
					}
				}
				continue
			}
			msg := clean(string(b))
			if msg != "session closed" {
				return errors.New(msg)
			}
			return nil
		}
		if _, err = os.Stdout.Write(filter.write(b)); err != nil {
			return err
		}
	}
}
func age(t time.Time) string {
	if t.IsZero() {
		return "offline"
	}
	if time.Since(t) < 12*time.Second {
		return "connected"
	}
	return "offline"
}
