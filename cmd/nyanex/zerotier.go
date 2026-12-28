package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

type ztNetwork struct {
	ID                                 string `json:"nwid"`
	Name, Status, Type, PortDeviceName string
	AssignedAddresses                  []string
}

func networkID(s string) bool { _, e := hex.DecodeString(s); return len(s) == 16 && e == nil }

const joinHelp = "Join the same private network on both machines and authorize each device in ZeroTier Central. On Linux use sudo zerotier-cli join NETWORK_ID. On NixOS set services.zerotierone.enable = true; and services.zerotierone.joinNetworks = [ \"NETWORK_ID\" ]; then rebuild."

func networks() ([]ztNetwork, error) {
	if _, e := exec.LookPath("zerotier-cli"); e != nil {
		return nil, fmt.Errorf("install and start ZeroTier One first. %s", joinHelp)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	args := []string{"-j", "listnetworks"}
	out, e := exec.CommandContext(ctx, "zerotier-cli", args...).Output()
	if e != nil {
		fmt.Fprintln(os.Stderr, "Reading ZeroTier membership may need local administrator access.")
		cmd := exec.CommandContext(ctx, "sudo", append([]string{"--", "zerotier-cli"}, args...)...)
		cmd.Stderr = os.Stderr
		out, e = cmd.Output()
		if e != nil {
			return nil, fmt.Errorf("cannot read ZeroTier membership. Check that ZeroTier One is running with sudo zerotier-cli listnetworks: %w", e)
		}
	}
	var ns []ztNetwork
	if e = json.Unmarshal(out, &ns); e != nil {
		return nil, fmt.Errorf("invalid ZeroTier membership response: %w", e)
	}
	return ns, nil
}

func chooseZT(ns []ztNetwork, id string, in *bufio.Scanner) (ztNetwork, error) {
	if id != "" && !networkID(id) {
		return ztNetwork{}, errors.New("expected a 16-digit hexadecimal ZeroTier network ID")
	}
	if id == "" {
		var private []ztNetwork
		for _, n := range ns {
			if n.Type == "PRIVATE" {
				private = append(private, n)
			}
		}
		switch len(private) {
		case 0:
			return ztNetwork{}, errors.New(joinHelp)
		case 1:
			id = private[0].ID
		default:
			for _, n := range private {
				fmt.Printf("  %s  %s  %s\n", clean(n.ID), clean(n.Name), clean(n.Status))
			}
			fmt.Print("Select a private network by ID: ")
			if !in.Scan() {
				return ztNetwork{}, errors.New("no network selected")
			}
			id = strings.TrimSpace(in.Text())
		}
	}
	for _, n := range ns {
		if strings.EqualFold(n.ID, id) {
			if n.Status != "OK" {
				return n, fmt.Errorf("ZeroTier network %s status %s. Authorize this device in the controller and wait for OK", id, clean(n.Status))
			}
			if n.Type != "PRIVATE" {
				return n, errors.New("select a private ZeroTier network")
			}
			return n, nil
		}
	}
	return ztNetwork{}, fmt.Errorf("this device has not joined network %s. %s", clean(id), joinHelp)
}

func ztIP(s string) bool {
	ip, e := netip.ParseAddr(s)
	return e == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsLoopback()
}
func ztEndpoint(s string) (string, bool) {
	host := s
	if h, port, e := net.SplitHostPort(s); e == nil {
		if port != "7443" {
			return "", false
		}
		host = h
	}
	if !ztIP(host) {
		return "", false
	}
	return net.JoinHostPort(host, "7443"), true
}
func ztInterface(n ztNetwork) (string, error) {
	if n.PortDeviceName == "" {
		return "", errors.New("ZeroTier has not created the network interface")
	}
	dev, e := net.InterfaceByName(n.PortDeviceName)
	if e != nil {
		return "", e
	}
	addrs, e := dev.Addrs()
	if e != nil {
		return "", e
	}
	for _, assigned := range n.AssignedAddresses {
		p, e := netip.ParsePrefix(assigned)
		if e != nil || !ztIP(p.Addr().String()) {
			continue
		}
		for _, local := range addrs {
			l, e := netip.ParsePrefix(local.String())
			if e == nil && l.Addr() == p.Addr() {
				return p.Addr().String(), nil
			}
		}
	}
	return "", errors.New("no assigned IPv4 address on the ZeroTier interface. Enable IPv4 assignment in the network controller")
}
func bindDevice(name string) func(string, string, syscall.RawConn) error {
	return func(_, _ string, c syscall.RawConn) error {
		var se error
		e := c.Control(func(fd uintptr) {
			se = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, name)
		})
		if e != nil {
			return e
		}
		return se
	}
}
func (c *Client) checkNetwork(verbose bool) error {
	if c.cfg.Network == "" {
		if c.cfg.Address == hostAddr {
			if e := routeCheck(); e != nil {
				return e
			}
			if verbose {
				fmt.Println("✓ WireGuard interface and route to 10.77.0.1")
			}
		}
		return nil
	}
	ns, e := networks()
	if e != nil {
		return e
	}
	n, e := chooseZT(ns, c.cfg.Network, nil)
	if e != nil {
		return e
	}
	if verbose {
		fmt.Println("✓ Authorized on private ZeroTier network", n.ID)
	}
	ip, e := ztInterface(n)
	if e != nil {
		return e
	}
	if verbose {
		fmt.Println("✓ Assigned", ip, "on", n.PortDeviceName)
	}
	host, _, _ := net.SplitHostPort(c.cfg.Address)
	if e = routeVia(host, n.PortDeviceName); e != nil {
		return e
	}
	if verbose {
		fmt.Println("✓ Route to server uses", n.PortDeviceName)
	}
	d := &net.Dialer{Control: bindDevice(n.PortDeviceName)}
	c.http.Transport.(*http.Transport).DialContext = d.DialContext
	return nil
}
