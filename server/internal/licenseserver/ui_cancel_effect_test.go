package licenseserver

import (
	"os/exec"
	"strings"
	"testing"
)

// The cancel dialog names the edition, seats and locked features the customer ends up with.
func TestUICancelEffectNamesConsequences(t *testing.T) {
	appJS := readEmbeddedFile(t, "ui/app.js")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	start := strings.Index(appJS, "const FEATURE_LABELS = {")
	fn := strings.Index(appJS, "function cancelEffect(")
	if start < 0 || fn < 0 {
		t.Fatal("cancelEffect missing")
	}
	end := fn + strings.Index(appJS[fn:], "\n  }") + 4
	script := "const cap = (s) => s.charAt(0).toUpperCase() + s.slice(1);\n" + appJS[start:end] + `
console.log(cancelEffect({
  before: { edition: 'professional', seats_total: 14 },
  after: { state: 'valid', edition: 'essential', seats_total: 9, devices_used: 12 },
  downgrade: { removed_features: ['kiosk_multi', 'location'] },
}).join(' | '));`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	for _, want := range []string{"edisi Essential (sekarang Professional)", "jatah 9 HP (sekarang 14)",
		"12 HP sudah terdaftar", "Terkunci sesudahnya: kiosk banyak aplikasi, lokasi GPS."} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
}
