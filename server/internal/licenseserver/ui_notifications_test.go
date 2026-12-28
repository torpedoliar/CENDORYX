package licenseserver

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// Every type the server can send has its own text and category in the panel, and each card
// leads to the page of RENCANA 4 for the operator's role.
func TestUINotificationPanelRules(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	types := map[string]string{}
	for typ, k := range problemKinds {
		types[typ] = k.Category
	}
	raw, err := json.Marshal(types)
	if err != nil {
		t.Fatal(err)
	}
	script := "const window = {};\n" + readEmbeddedFile(t, "ui/notifications.js") + `
const assert = require('assert');
const n = window.CendoryxNotifications;
const one = (type, installation) => ({ type, count: 1, subject: { customer_id: 'c1', installation_id: installation, name: 'PT <b>' }, severity: 'warning' });
const many = (type) => ({ type, count: 3, subject: null, severity: 'warning' });

for (const [type, category] of Object.entries(` + string(raw) + `)) {
  assert.strictEqual(n.category(type), category, type);
  assert.ok(!n.title(many(type)).includes('Peringatan baru'), 'no text for ' + type);
}
const path = (g, role) => n.destination(g, role || 'owner').path;
for (const type of ['expired', 'expiring', 'pending_pickup', 'silent', 'task_failed', 'task_ended', 'duplicate_identity', 'registration_expired', 'no_server']) {
  assert.strictEqual(path(one(type), 'viewer'), 'customer/c1', type);
}
assert.deepStrictEqual(['expired', 'expiring', 'registration_expired', 'pending_pickup', 'silent', 'no_server'].map((t) => path(many(t))),
  ['licenses', 'expiring', 'codes', 'customers', 'customers', 'customers']);
assert.deepStrictEqual(['expired', 'expiring', 'registration_expired'].map((t) => path(many(t), 'viewer')), ['customers', 'customers', 'customers']);
assert.deepStrictEqual([path(many('backup_failed')), path(many('update_failed')), path(many('made_up'))], ['backup', 'updates', 'overview']);
assert.strictEqual(n.destination(one('silent', 'i1'), 'owner').spot, '#installation-detail');
// Owner-only pages stay closed to other roles, and an inherited name is not a type.
for (const role of ['viewer', 'operator']) assert.deepStrictEqual([path(many('backup_failed'), role), path(many('update_failed'), role)], ['overview', 'overview']);
assert.strictEqual(path(one('toString')), 'overview');
assert.strictEqual(n.title(one('expired')), 'Lisensi PT <b> sudah habis');
assert.strictEqual(n.title(many('silent')), '3 server terputus');
assert.strictEqual(n.title(many('toString')), '3 peringatan baru');

assert.ok(n.inFilter(many('silent'), 'customer') && n.inFilter(many('no_server'), 'customer') && !n.inFilter(many('expired'), 'customer'));
assert.ok(n.inFilter(many('expired'), 'action') && !n.inFilter({ type: 'pending_pickup', severity: 'info' }, 'action'));

const now = new Date(2026, 4, 10, 9, 0);
const at = (day, hour) => ({ latest_at: new Date(2026, 4, day, hour).toISOString() });
assert.deepStrictEqual(n.byDay([at(9, 23), at(10, 1), at(1, 5), at(10, 8)], now).map((s) => [s.label === 'Hari ini' || s.label === 'Kemarin' ? s.label : 'date', s.items.length]),
  [['Hari ini', 2], ['Kemarin', 1], ['date', 1]]);
console.log('notifications-ok');
`
	cmd := exec.Command(node)
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "notifications-ok") {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

func TestUINotificationPanelIsWired(t *testing.T) {
	page := readEmbeddedFile(t, "ui/index.html")
	panel := strings.Index(page, `<script src="/assets/notifications.js">`)
	app := strings.Index(page, `<script src="/assets/app.js">`)
	if panel < 0 || panel > app || !strings.Contains(page, `id="bell-root"`) {
		t.Fatalf("index.html: notifications.js at %d, app.js at %d, bell-root %v", panel, app, strings.Contains(page, `id="bell-root"`))
	}
	// Customer names reach the panel as text only.
	for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML"} {
		if strings.Contains(readEmbeddedFile(t, "ui/notifications.js"), sink) {
			t.Errorf("notifications.js uses %s", sink)
		}
	}
}
