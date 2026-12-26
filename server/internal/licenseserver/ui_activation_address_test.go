package licenseserver

import (
	"os/exec"
	"strings"
	"testing"
)

// The activation code comes with the server address to type next to it, and the task
// form only promises a customer approval for tasks that wait for one.
func TestUIActivationAddressAndTaskApprovalText(t *testing.T) {
	appJS := readEmbeddedFile(t, "ui/app.js")
	html := readEmbeddedFile(t, "ui/index.html")
	for _, id := range []string{`id="code-server-url"`, `id="copy-code-server-url"`, `id="inst-task-approval"`} {
		if !strings.Contains(html, id) {
			t.Fatalf("ui/index.html missing %s", id)
		}
	}
	if !strings.Contains(appJS, "showActivationServerUrl();") || strings.Contains(html, "admin pelanggan harus menyetujuinya di MDM sebelum dijalankan") {
		t.Fatal("activation result has no address, or every task still promises an approval")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	body := func(name string) string {
		start := strings.Index(appJS, "function "+name+"(")
		if start < 0 {
			t.Fatal(name + " missing")
		}
		return appJS[start:start+strings.Index(appJS[start:], "\n  }")+4] + "\n"
	}
	script := `const els = {}; const $ = (id) => els[id] || (els[id] = { value: '', textContent: '', classList: { toggle() {} } });
const state = { publicUrl: 'https://lisensi.contoh.invalid' };
` + body("showActivationServerUrl") + body("syncTaskActionFields") + `
showActivationServerUrl();
const got = [els['code-server-url'].textContent];
for (const action of ['refresh_status', 'sync_license']) { $('inst-task-action').value = action; syncTaskActionFields(); got.push(els['inst-task-approval'].textContent); }
console.log(got.join('\n'));`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 || lines[0] != "https://lisensi.contoh.invalid" || !strings.Contains(lines[1], "tanpa persetujuan") || !strings.Contains(lines[2], "sesudah admin pelanggan menyetujuinya") {
		t.Fatalf("got %s", out)
	}
}
