package main

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const hostAddr = "10.77.0.1:7443"
const localAddr = "127.0.0.1:7443"
const wgName = "nyanex"

type ClientConfig struct{ Address, Pin, Name, IP, Peer, Network string }
type wireKey struct{ Private, Public string }

func wgKey(dir string) (wireKey, error) {
	var k wireKey
	path := filepath.Join(dir, "wireguard-key.json")
	err := load(path, &k)
	if !errors.Is(err, os.ErrNotExist) {
		return k, err
	}
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return k, err
	}
	raw[0] &= 248
	raw[31] &= 127
	raw[31] |= 64
	priv, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return k, err
	}
	k = wireKey{base64.StdEncoding.EncodeToString(raw), base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())}
	return k, save(path, k)
}
func pubKey(s string) bool {
	b, e := base64.StdEncoding.DecodeString(s)
	return e == nil && len(b) == 32 && base64.StdEncoding.EncodeToString(b) == s && s != base64.StdEncoding.EncodeToString(make([]byte, 32))
}
func clientIP(s string) bool {
	a, e := netip.ParseAddr(s)
	return e == nil && a.Is4() && netip.MustParsePrefix("10.77.0.0/24").Contains(a) && a.As4()[3] >= 2 && a.As4()[3] <= 254
}
func lock(dir, name string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another Nyanex operation is active")
	}
	return func() { f.Close() }, nil
}
func hostWire(dir, peerIP, key string) error {
	unlock, err := lock(dir, "setup.lock")
	if err != nil {
		return err
	}
	defer unlock()
	k, err := wgKey(dir)
	if err != nil {
		return err
	}
	_, pin, err := identity(dir)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "nyanex.conf")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = []byte(fmt.Sprintf("[Interface]\nAddress = 10.77.0.1/24\nListenPort = 51820\nPrivateKey = %s\n", k.Private))
	} else if err != nil {
		return err
	}
	if peerIP != "" {
		if !clientIP(peerIP) || !pubKey(key) {
			return errors.New("expected an unused 10.77.0.2–254 address and a WireGuard public key")
		}
		if strings.Contains(string(data), "AllowedIPs = "+peerIP+"/32\n") || strings.Contains(string(data), "PublicKey = "+key+"\n") {
			return errors.New("peer address or public key is already configured")
		}
		data = append(data, []byte(fmt.Sprintf("\n[Peer]\nPublicKey = %s\nAllowedIPs = %s/32\n", key, peerIP))...)
	}
	if err = writePrivate(path, data); err != nil {
		return err
	}
	fmt.Printf(" /ᐠ. .ᐟ\\  Nyanex receiver\n\nWireGuard public key   %s\nReceiver fingerprint   %s\n\n", k.Public, pin)
	fmt.Printf("Keep %s private. Install the receiver profile:\n  sudo install -d -m 700 /etc/wireguard\n  sudo install -m 600 %q /etc/wireguard/nyanex.conf\n", path, path)
	fmt.Println("  sudo wg-quick up nyanex\nFor a running interface, apply new peers with:\n  sudo bash -c 'wg syncconf nyanex <(wg-quick strip nyanex)'\n\nAllow UDP 51820 to this PC and forward it at your router for IPv4 NAT.\nAllow TCP 7443 only on the nyanex interface. Start nyanex host --wireguard.\nOn each other machine run nyanex setup --wireguard and use a unique VPN address.")
	return nil
}
func endpoint(s string) bool {
	host, port, err := net.SplitHostPort(s)
	if err != nil || host == "" {
		return false
	}
	n, e := strconv.Atoi(port)
	if e != nil || n < 1 || n > 65535 {
		return false
	}
	if _, e := netip.ParseAddr(host); e == nil {
		return true
	}
	for _, r := range host {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-') {
			return false
		}
	}
	return len(host) <= 253
}
func setup(dir string, local, zt bool) error {
	unlock, err := lock(dir, "setup.lock")
	if err != nil {
		return err
	}
	defer unlock()
	in := bufio.NewScanner(os.Stdin)
	ask := func(label, def string, valid func(string) bool) (string, error) {
		for {
			fmt.Printf("%s", label)
			if def != "" {
				fmt.Printf(" [%s]", def)
			}
			fmt.Print(": ")
			if !in.Scan() {
				return "", io.EOF
			}
			s := strings.TrimSpace(in.Text())
			if s == "" {
				s = def
			}
			if valid(s) {
				return s, nil
			}
			fmt.Println("That value looks incomplete. Try again.")
		}
	}
	_, id, err := identity(dir)
	if err != nil {
		return err
	}
	if zt {
		fmt.Println(joinHelp)
		fmt.Println("Get the server address, network ID and fingerprint from Setup (p) on the server.")
	} else {
		fmt.Println(" /ᐠ. .ᐟ\\  Pair this machine\n\nOn the receiver, run nyanex init. Get its fingerprint and WireGuard public key over a trusted channel.")
	}
	name, _ := os.Hostname()
	if !validName(name) {
		name = "my-machine"
	}
	c := ClientConfig{Address: hostAddr}
	if c.Name, err = ask("Device name", name, validName); err != nil {
		return err
	}
	if c.Pin, err = ask("Receiver fingerprint", "", func(s string) bool { return decodePin(s) == nil }); err != nil {
		return err
	}
	if local {
		c.Address = localAddr
	} else if zt {
		if c.Network, err = ask("Private ZeroTier network ID", "", networkID); err != nil {
			return err
		}
		addr, e := ask("Server ZeroTier address", "", func(a string) bool { _, ok := ztEndpoint(a); return ok })
		if e != nil {
			return e
		}
		c.Address, _ = ztEndpoint(addr)
	} else {
		ep, err := ask("Receiver public hostname or IP with UDP port (example home.example.net:51820)", "", endpoint)
		if err != nil {
			return err
		}
		pub, err := ask("Receiver WireGuard public key", "", pubKey)
		if err != nil {
			return err
		}
		c.Peer = pub
		if c.IP, err = ask("Unused client tunnel address", "10.77.0.2", clientIP); err != nil {
			return err
		}
		k, err := wgKey(dir)
		if err != nil {
			return err
		}
		profile := fmt.Sprintf("[Interface]\nAddress = %s/32\nPrivateKey = %s\n\n[Peer]\nPublicKey = %s\nEndpoint = %s\nAllowedIPs = 10.77.0.1/32\nPersistentKeepalive = 25\n", c.IP, k.Private, pub, ep)
		path := filepath.Join(dir, "nyanex.conf")
		if err = writePrivate(path, []byte(profile)); err != nil {
			return err
		}
		fmt.Printf("\n1. On the receiver, run\n   nyanex add-peer %s %s\n   Follow its install/reload instructions.\n", c.IP, k.Public)
		fmt.Printf("2. On this machine, install the private profile\n   sudo install -d -m 700 /etc/wireguard\n   sudo install -m 600 %q /etc/wireguard/nyanex.conf\n", path)
		fmt.Println("3. On NixOS, add this to configuration.nix and run sudo nixos-rebuild switch\n   networking.wg-quick.interfaces.nyanex.configFile = \"/etc/wireguard/nyanex.conf\";\n   Or with wireguard-tools already installed, run sudo wg-quick up nyanex.")
	}
	if err = save(filepath.Join(dir, "connection.json"), c); err != nil {
		return err
	}
	fmt.Printf("\nDevice fingerprint   %s\n\nUse nyanex doctor to test the route,\nlistener, and receiver identity. Compare the\ndevice fingerprint on both screens before approving it.\n", id)
	return nil
}
func wgInterface() error {
	data, err := exec.Command("ip", "-j", "-d", "link", "show", "dev", wgName).Output()
	if err != nil {
		return errors.New("nyanex interface missing. Run nyanex setup --wireguard (client) or nyanex init (host), then bring up WireGuard")
	}
	var links []struct {
		LinkInfo struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
	}
	if json.Unmarshal(data, &links) != nil || len(links) != 1 || links[0].LinkInfo.Kind != "wireguard" {
		return errors.New("nyanex interface must be a WireGuard interface")
	}
	return nil
}
func routeCheck() error {
	if err := wgInterface(); err != nil {
		return err
	}
	return routeVia("10.77.0.1", wgName)
}
func routeVia(host, dev string) error {
	data, err := exec.Command("ip", "-j", "route", "get", host).Output()
	if err != nil {
		return err
	}
	var routes []struct{ Dev string }
	if json.Unmarshal(data, &routes) != nil || len(routes) == 0 || routes[0].Dev != dev {
		return fmt.Errorf("route to %s must use %s. Check the overlay routes", host, dev)
	}
	return nil
}

type Client struct {
	cfg  ClientConfig
	http *http.Client
	id   string
}

func client(dir string) (*Client, error) {
	var cfg ClientConfig
	if err := load(filepath.Join(dir, "connection.json"), &cfg); err != nil {
		return nil, errors.New("run nyanex setup first")
	}
	return clientForProfile(dir, cfg)
}

func clientForProfile(dir string, cfg ClientConfig) (*Client, error) {
	valid := cfg.Address == hostAddr || cfg.Address == localAddr
	if cfg.Network != "" {
		h, p, e := net.SplitHostPort(cfg.Address)
		valid = e == nil && p == "7443" && ztIP(h) && networkID(cfg.Network)
	}
	if !valid || decodePin(cfg.Pin) != nil {
		return nil, errors.New("invalid receiver profile. Run nyanex setup")
	}
	cert, id, err := identity(dir)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{TLSClientConfig: pinned(cert, cfg.Pin), MaxIdleConnsPerHost: 1}
	return &Client{cfg, &http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, id}, nil
}
func (c *Client) call(path string, a *Action) (Snapshot, error) {
	var s Snapshot
	method := "GET"
	var body io.Reader
	if a != nil {
		b, err := json.Marshal(a)
		if err != nil {
			return s, err
		}
		body = strings.NewReader(string(b))
		method = "POST"
	}
	req, err := http.NewRequest(method, "https://"+c.cfg.Address+"/v1/"+path, body)
	if err != nil {
		return s, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return s, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return s, fmt.Errorf("%d · %s", resp.StatusCode, strings.TrimSpace(clean(string(b))))
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 6<<20)).Decode(&s)
	return s, err
}
func (c *Client) doctor() error {
	if e := c.checkNetwork(true); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	dial := c.http.Transport.(*http.Transport).DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	sock, err := dial(ctx, "tcp", c.cfg.Address)
	if err != nil {
		if c.cfg.Network != "" {
			return fmt.Errorf("server unreachable on ZeroTier. Check the server address, nyanex host, and TCP 7443 on the overlay interface: %w", err)
		}
		return fmt.Errorf("receiver unreachable. Check the public UDP port/forward, peer keys, firewall and nyanex host: %w", err)
	}
	defer sock.Close()
	fmt.Println("✓ TCP connection to", c.cfg.Address)
	if c.cfg.Network == "" && c.cfg.Address == hostAddr {
		out, e := exec.Command("wg", "show", wgName, "latest-handshakes").Output()
		if e != nil {
			fmt.Println("  Handshake timestamp needs local privileges. Inspect with sudo wg show nyanex latest-handshakes.")
		} else {
			for _, line := range strings.Split(string(out), "\n") {
				fields := strings.Fields(line)
				if len(fields) == 2 && fields[0] == c.cfg.Peer {
					stamp, e := strconv.ParseInt(fields[1], 10, 64)
					if e == nil && stamp > 0 {
						fmt.Printf("✓ Last WireGuard handshake %s ago\n", time.Since(time.Unix(stamp, 0)).Round(time.Second))
					}
				}
			}
		}
	}
	conf := c.http.Transport.(*http.Transport).TLSClientConfig
	tlsConn := tls.Client(sock, conf)
	if err = tlsConn.HandshakeContext(ctx); err != nil {
		return err
	}
	fmt.Println("✓ Receiver key matches the pinned fingerprint")
	s, err := c.call("health", nil)
	if err != nil {
		return fmt.Errorf("device status: %w. For first pairing, run nyanex connect", err)
	}
	if s.Device.State == "unknown" {
		fmt.Println("✓ Ready for first pairing. Run nyanex.")
		return nil
	}
	if s.Device.State == "revoked" {
		return errors.New("this device has been revoked by the receiver")
	}
	fmt.Println("✓ Device approval:", s.Device.State)
	return nil
}
