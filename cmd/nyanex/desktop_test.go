package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopPairKeepsWorkingProfileOnFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connection.json")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, state string
		success   bool
	}{
		{"device", "revoked", false}, {"different", "approved", false}, {"device", "pending", true}, {"device", "approved", true},
	} {
		t.Run(tc.id+"-"+tc.state, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.state == "revoked" {
					http.Error(w, "revoked", 403)
					return
				}
				json.NewEncoder(w).Encode(Snapshot{Device: Device{ID: tc.id, State: tc.state}})
			}))
			defer srv.Close()
			c := &Client{cfg: ClientConfig{Address: strings.TrimPrefix(srv.URL, "https://"), Name: "desktop"}, http: srv.Client(), id: "device"}
			_, err := pairDesktop(c, path)
			if (err == nil) != tc.success {
				t.Fatalf("pairing error %v", err)
			}
			if !tc.success {
				if data, e := os.ReadFile(path); e != nil || string(data) != "original" {
					t.Fatal("profile changed", e)
				}
			} else {
				var saved ClientConfig
				if err := load(path, &saved); err != nil || saved != c.cfg {
					t.Fatal("profile not persisted", err)
				}
			}
		})
	}
}
