package licenseserver

import (
	"strings"
	"testing"
)

// TestUIInstallationDetail pins the structural hooks for the Task 7 drill-down without Node:
// customer groups, the four detail sub-tabs, the activity diff columns, and the "Terputus"
// wording that replaces any "dead" claim.
func TestUIInstallationDetail(t *testing.T) {
	html := readEmbeddedFile(t, "ui/index.html")
	for _, needle := range []string{
		`id="installations-by-customer"`,
		`id="installation-detail"`,
		`id="inst-tab-summary"`,
		`id="inst-tab-activity"`,
		`id="inst-tab-license"`,
		`id="inst-tab-tasks"`,
		`id="inst-activity-table"`,
		`data-testid="connection-note"`,
	} {
		if !strings.Contains(html, needle) {
			t.Fatalf("index.html missing %s", needle)
		}
	}
	tabStart := strings.Index(html, `id="tab-installations"`)
	tabEnd := strings.Index(html[tabStart:], `<!-- TAB: KODE AKTIVASI -->`)
	if tabStart < 0 || tabEnd < 0 {
		t.Fatal("could not locate the Instalasi tab block")
	}
	tab := html[tabStart : tabStart+tabEnd]
	for _, needle := range []string{`id="installations-by-customer"`, `id="installation-detail"`, "Putus koneksi tidak berarti server mati"} {
		if !strings.Contains(tab, needle) {
			t.Fatalf("Instalasi tab missing %s", needle)
		}
	}
	for _, forbidden := range []string{">Mati<", "server mati<"} {
		if strings.Contains(tab, forbidden) {
			t.Fatalf("Instalasi tab must not claim a dead server: found %q", forbidden)
		}
	}

	// The Tasks tab describes that execution happens on the MDM; no run/propose buttons here.
	for _, forbidden := range []string{"inst-tasks-run", "Run task", "Jalankan tugas"} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("Instalasi tab must not offer remote execution control %q", forbidden)
		}
	}

	appJS := readEmbeddedFile(t, "ui/app.js")
	for _, needle := range []string{
		"renderInstallationsByCustomer",
		"selectedInstallation",
		"/activity?customer_id=",
		"connectionStateLabel",
		"'Terputus'",
		"'Belum pernah terhubung'",
		"'Terhubung'",
		"'inst-panel-' + tab",
		"data-inst-tab",
		"selectedInstallationTasks",
		"/tasks'",
	} {
		if !strings.Contains(appJS, needle) {
			t.Fatalf("app.js missing %s", needle)
		}
	}
	if strings.Contains(appJS, `'Mati'`) || strings.Contains(appJS, `"Mati"`) {
		t.Fatal("app.js must not label a disconnected installation as dead")
	}
	// The activity URL must be built from the selected installation's own customer id.
	if !strings.Contains(appJS, "/activity?customer_id=' + encodeURIComponent(") {
		t.Fatal("activity fetch must bind customer_id from the selected installation")
	}
}
