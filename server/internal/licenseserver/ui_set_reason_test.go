package licenseserver

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Every reason the server can write on a license set has words in the console's package
// history, so no raw code such as add_package reaches the screen.
func TestUISetReasonsHaveWords(t *testing.T) {
	appJS := readEmbeddedFile(t, "ui/app.js")
	start := strings.Index(appJS, "const SET_REASONS = {")
	if start < 0 {
		t.Fatal("app.js has no SET_REASONS map")
	}
	words := appJS[start : start+strings.Index(appJS[start:], "};")]

	written := regexp.MustCompile(`(?:setReason = |\bReason:\s+)"([a-z0-9_]+)"`)
	seen := map[string]bool{}
	for _, file := range []string{"planner.go", "licensesets.go", "memstore.go", "store.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range written.FindAllStringSubmatch(string(src), -1) {
			seen[m[1]] = true
		}
	}
	if !seen["add_package"] || !seen["issue"] {
		t.Fatalf("reason scan found too little: %v", seen)
	}
	for reason := range seen {
		if !regexp.MustCompile(`\b` + reason + `: '`).MatchString(words) {
			t.Errorf("set reason %q has no words in SET_REASONS", reason)
		}
	}
	for _, raw := range []string{"cell(s.reason ||", "+ p.ended_reason +"} {
		if strings.Contains(appJS, raw) {
			t.Errorf("app.js still prints a raw code: %s", raw)
		}
	}
}
