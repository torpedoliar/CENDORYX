package licenseserver

import (
	"os/exec"
	"strings"
	"testing"
)

// A failed task shows the cause the MDM reported, when it reported one.
func TestUITaskTableShowsFailureReason(t *testing.T) {
	appJS := readEmbeddedFile(t, "ui/app.js")
	if !strings.Contains(appJS, "const reason = taskFailureReason(t);") {
		t.Fatal("task table does not render the failure reason")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	start := strings.Index(appJS, "function taskFailureReason(")
	if start < 0 {
		t.Fatal("taskFailureReason missing")
	}
	fn := appJS[start : start+strings.Index(appJS[start:], "\n  }")+4]
	script := fn + `
const got = [
  { status: 'failed', result_summary: 'official upgrade failed' },
  { status: 'manual_check_required', error_message: 'periksa updater', result_summary: 'x' },
  { status: 'failed' },
  { status: 'succeeded', result_summary: 'license applied' },
].map(taskFailureReason);
console.log(JSON.stringify(got));`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if want := `["official upgrade failed","periksa updater","",""]`; strings.TrimSpace(string(out)) != want {
		t.Fatalf("reasons = %s, want %s", out, want)
	}
}
