package licenseserver

import (
	"os/exec"
	"strings"
	"testing"
)

// The combined end date is explained only when another package runs longer.
func TestUIExpiryNoteExplainsEarliestPackage(t *testing.T) {
	appJS := readEmbeddedFile(t, "ui/app.js")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	start := strings.Index(appJS, "function expiryNote(")
	if start < 0 {
		t.Fatal("expiryNote missing")
	}
	script := "const cap = (s) => s; const fmtDay = (s) => s.slice(0, 10); const PKG_LABELS = { base: 'Utama', seats: 'Tambahan jatah' };\n" +
		appJS[start:start+strings.Index(appJS[start:], "\n  }")+4] + `
const base = { kind: 'base', seats: 10, counted: true, expires_at: '2028-12-26T00:00:00Z' };
const extra = { kind: 'seats', seats: 5, counted: true, expires_at: '2027-12-26T00:00:00Z' };
console.log(JSON.stringify([expiryNote([base, extra]), expiryNote([base]), expiryNote([base, { ...extra, expires_at: base.expires_at }])]));`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	want := `["Tanggal 2027-12-26 adalah akhir paket yang habis paling dulu: Tambahan jatah (5 jatah). Paket lain tetap berlaku: Utama (10 jatah) sampai 2028-12-26.","",""]`
	if strings.TrimSpace(string(out)) != want {
		t.Fatalf("got %s", out)
	}
}
