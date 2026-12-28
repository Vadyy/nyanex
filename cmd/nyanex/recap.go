package main

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

// The public compaction item carries no summary text. Keep a bounded,
// extractive handoff inside this project's chat file. Never copy command
// output, private reasoning, or any Codex account identifiers into it.
func excerpt(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + "…"
}

// Keep the original goal, key lines from earlier turns and the latest
// exchanges in chronological order. This also works on pre-recap files.
func recap(messages []message) string {
	var goal string
	var notes, exchanges, commands []string
	for _, m := range messages {
		switch m.Role {
		case "user":
			if goal == "" {
				goal = "Initial request: " + excerpt(m.Text, 1000)
				continue
			}
			exchanges = append(exchanges, "User: "+excerpt(m.Text, 650))
		case "assistant":
			reply := excerpt(m.Text, 650)
			exchanges = append(exchanges, "Assistant: "+reply)
			for line := range strings.SplitSeq(m.Text, "\n") {
				lower := strings.ToLower(line)
				if slices.ContainsFunc([]string{"decided", "must ", "remaining", "next step", "blocked", "failed", "todo:"}, func(word string) bool { return strings.Contains(lower, word) }) {
					notes = append(notes, excerpt(line, 330))
					break
				}
			}
		case "command":
			// Shell commands can begin with credentials or assignments.
			// Only record a recognized program and a coarse outcome.
			program := "vm_shell"
			if fields := strings.Fields(m.Text); len(fields) > 0 {
				switch fields[0] {
				case "go", "cargo", "git", "npm", "pnpm", "yarn", "make", "cmake", "python", "python3", "pytest", "rustc", "node", "rg":
					program = fields[0]
				}
			}
			outcome := "did not succeed"
			if strings.HasPrefix(m.Output, "exit 0\n") {
				outcome = "succeeded"
			}
			commands = append(commands, program+" "+outcome)
		}
	}
	tail := func(lines []string, n int) []string { return lines[max(0, len(lines)-n):] }
	latest := strings.Join(tail(exchanges, 12), "\n")
	result := []string{goal}
	for _, note := range tail(notes, 6) {
		if !strings.Contains(latest, note) {
			result = append(result, "Note: "+note)
		}
	}
	result = append(result, latest)
	if len(commands) > 0 {
		result = append(result, "Recent tools: "+strings.Join(tail(commands, 6), ", "))
	}
	return strings.TrimSpace(strings.Join(result, "\n"))
}

// Replay verbatim recent messages plus a local synopsis of the omitted prefix.
// When every message fits, avoid paying for the same context twice.
func (c *conversation) refreshRecap() {
	start, _ := c.replayWindow()
	if start == 0 {
		c.Recap = recap(c.Messages)
	} else {
		c.Recap = recap(c.Messages[:start])
	}
}

func recent(messages []message) (int, []string) {
	var lines []string
	left := 64000
	start := 0
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		m.Images = nil // Local attachment IDs have no meaning to Codex.
		b, _ := json.Marshal(m)
		if len(b) > left {
			start = i + 1
			break
		}
		lines = append(lines, string(b))
		left -= len(b)
	}
	slices.Reverse(lines)
	return start, lines
}

func (c conversation) resumePrompt(prompt string) string {
	if len(c.Messages) == 0 {
		return prompt
	}
	start, lines := c.replayWindow()
	if start > 0 {
		if c.Recap == "" {
			c.refreshRecap()
		}
		lines = append([]string{"Earlier project recap (excerpts):", c.Recap}, lines...)
	}
	return "Earlier Nyanex conversation for context (may be partial):\n" + strings.Join(lines, "\n") + "\nCurrent request:\n" + prompt
}

func (c conversation) replayWindow() (int, []string) {
	boundary := min(max(c.CompactedThrough, 0), len(c.Messages))
	start, lines := recent(c.Messages[boundary:])
	return boundary + start, lines
}
