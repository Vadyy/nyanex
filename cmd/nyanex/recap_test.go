package main

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestResumeScopeAndWindow(t *testing.T) {
	c := conversation{Messages: []message{
		{Role: "user", Text: "Build a calendar"},
		{Role: "assistant", Text: "We decided to support offline mode."},
		{Role: "command", Text: "PASSWORD=private-argument make", Output: "exit 0\nprivate-output"},
		{Role: "summary", Text: "private-reasoning"},
	}}
	for range 20 {
		c.Messages = append(c.Messages, message{Role: "assistant", Text: strings.Repeat("猫", 2000)})
	}
	c.Messages = append(c.Messages, message{Role: "user", Text: "latest request"})
	// A transcript saved before the update should work without migration.
	original := c.resumePrompt("continue")
	c.refreshRecap()
	if len(c.Recap) > 12000 || !utf8.ValidString(c.Recap) || c.resumePrompt("continue") != original {
		t.Fatal("unstable or oversized recap")
	}
	for _, term := range []string{"Build a calendar", "offline mode", "latest request", "vm_shell succeeded", "Current request:\ncontinue"} {
		if strings.Count(original, term) != 1 {
			t.Fatal("missing or duplicated", term)
		}
	}
	if strings.Contains(original, "private-") {
		t.Fatal("included tool or reasoning data")
	}
	sidebar, _ := json.Marshal(history{c}.summaries())
	if strings.Contains(string(sidebar), "calendar") {
		t.Fatal("recap leaked into sidebar")
	}
	c = conversation{Messages: []message{{Role: "user", Text: "original goal"}, {Role: "assistant", Text: "progress"}}}
	c.refreshRecap()
	if strings.Contains(c.resumePrompt("next"), "recap") {
		t.Fatal("duplicated short conversation")
	}
	c.CompactedThrough = len(c.Messages)
	c.Messages = append(c.Messages, message{Role: "compact"}, message{Role: "user", Text: "after compaction"})
	c.refreshRecap()
	resumed := c.resumePrompt("next")
	if !strings.Contains(resumed, "Earlier project recap") || strings.Count(resumed, "original goal") != 1 || strings.Count(resumed, "after compaction") != 1 {
		t.Fatal(resumed)
	}
}
