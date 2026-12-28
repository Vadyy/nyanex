package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestPanelLayout(t *testing.T) {
	rows := []row{{id: "device", name: "laptop", state: "approved", detail: "connected"}}
	for i := 0; i < 25; i++ {
		rows = append(rows, row{id: strings.Repeat("x", i+1), name: "作業" + strings.Repeat("a", i), state: "approved", project: true})
	}
	for _, size := range [][2]int{{90, 25}, {42, 14}, {26, 12}} {
		for _, host := range []bool{false, true} {
			m := panel{width: size[0], height: size[1], deviceState: "approved", rows: rows[1:], index: 24}
			if host {
				m.host = &Hub{}
				m.rows = rows
				m.index = 25
			} else {
				m.client = &Client{}
			}
			view := ansi.Strip(m.View())
			lines := strings.Split(view, "\n")
			if len(lines) != size[1] || !strings.Contains(lines[len(lines)-1], "quit") {
				t.Fatalf("footer at %v: %q", size, view)
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > size[0] {
					t.Fatalf("overflow: %q", line)
				}
			}
			if !strings.Contains(view, "❯ 作業") || !strings.Contains(view, "Projects") || host && !strings.Contains(view, "Devices") {
				t.Fatalf("selection or section missing: %q", view)
			}
		}
	}
}
