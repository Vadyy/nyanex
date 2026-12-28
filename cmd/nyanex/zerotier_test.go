package main

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
)

func TestZeroTierSelection(t *testing.T) {
	const id = "abcdabcd12345678"
	var ns []ztNetwork
	if err := json.Unmarshal([]byte(`[{"nwid":"abcdabcd12345678","name":"home","status":"OK","type":"PRIVATE","portDeviceName":"ztexample","assignedAddresses":["10.8.0.2/24"]}]`), &ns); err != nil {
		t.Fatal(err)
	}
	n, e := chooseZT(ns, "", nil)
	if e != nil || n.ID != id || n.PortDeviceName != "ztexample" {
		t.Fatal(n, e)
	}
	second := n
	second.ID = "1234567812345678"
	both := append(ns, second)
	n, e = chooseZT(both, "", bufio.NewScanner(strings.NewReader(second.ID+"\n")))
	if e != nil || n.ID != second.ID {
		t.Fatal(n, e)
	}
	for _, change := range []func(*ztNetwork){func(n *ztNetwork) { n.Type = "PUBLIC" }, func(n *ztNetwork) { n.Status = "ACCESS_DENIED" }, func(n *ztNetwork) { n.ID = second.ID }} {
		n = ns[0]
		change(&n)
		if _, e := chooseZT([]ztNetwork{n}, id, nil); e == nil {
			t.Fatal("accepted", n)
		}
	}
}
func TestZeroTierEndpoints(t *testing.T) {
	for _, s := range []string{"10.77.0.1", "10.77.0.1:7443"} {
		if addr, ok := ztEndpoint(s); !ok || addr != hostAddr {
			t.Fatal(s, addr)
		}
	}
	for _, s := range []string{"127.0.0.1", "0.0.0.0", "host", "10.2.3.4:22", "ff02::1"} {
		if _, ok := ztEndpoint(s); ok {
			t.Fatal(s)
		}
	}
}
