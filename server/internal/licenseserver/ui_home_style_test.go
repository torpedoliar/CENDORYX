package licenseserver

import (
	"os/exec"
	"strings"
	"testing"
)

func uiSlice(t *testing.T, src, from, to string) string {
	t.Helper()
	a, b := strings.Index(src, from), strings.Index(src, to)
	if a < 0 || b < a {
		t.Fatalf("app.js: %q..%q not found", from, to)
	}
	return src[a:b]
}

// Several problems of one kind are one row on Beranda, every item keeps its own action inside
// it, and the top lamp only ever states what is known.
func TestUIHomeGroupsRowsAndReportsDataStatus(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	appJS := readEmbeddedFile(t, "ui/app.js")
	script := `
const assert = require('assert');
function fake(tag, cls, text) {
  const e = { tag, className: cls || '', textContent: text == null ? '' : text, children: [], attrs: {},
    appendChild(c) { e.children.push(c); return c; }, append(...c) { e.children.push(...c); }, setAttribute(k, v) { e.attrs[k] = v; } };
  e.classList = {
    toggle(c, on) { const s = new Set(e.className.split(' ').filter(Boolean)); if (on) s.add(c); else s.delete(c); e.className = [...s].join(' '); },
    contains(c) { return e.className.split(' ').includes(c); },
  };
  return e;
}
const window = {};
const document = { createElementNS: (ns, tag) => fake(tag) };
` + readEmbeddedFile(t, "ui/notifications.js") + `
const nodes = {};
const $ = (id) => nodes[id] || (nodes[id] = fake('div'));
const el = fake;
const clearEl = (e) => { e.children = []; };
const actionButton = (text, cls, fn) => Object.assign(fake('button', 'btn ' + cls, text), { onclick: fn });
const BLOCKED = 'diblokir.';
let ran = [];
const row = (kind, tone, title) => ({ kind, tone, title, why: 'w', label: 'Periksa', run: () => ran.push(title) });
const attentionRows = () => ({ total: 4, list: [row('pending_pickup', 'warn', 'a'), row('silent', 'warn', 'solo'), row('pending_pickup', 'bad', 'b'), row('pending_pickup', 'warn', 'c')] });
` + uiSlice(t, appJS, "  const GROUP_WHY = {", "  function renderDelivery(ov) {") +
		uiSlice(t, appJS, "  let dataLoadedAt = null;", "  // The bell lives") +
		uiSlice(t, appJS, "  function emptyTable(", "  // Offline QR") + `
const find = (e, test) => (test(e) ? [e] : []).concat(...(e.children || []).map((c) => find(c, test)));
const strong = (li) => find(li, (e) => e.tag === 'strong')[0].textContent;

renderAttention({});
const rows = $('attention-list').children;
assert.deepStrictEqual(rows.map(strong), ['3 lisensi belum diambil', 'solo']);
assert.ok(rows[0].classList.contains('bad'), 'the group takes its worst tone');
const sub = find(rows[0], (e) => e.className.startsWith('attn-group'))[0];
assert.ok(sub.classList.contains('hidden'));
assert.deepStrictEqual(sub.children.map(strong), ['a', 'b', 'c']);
for (const li of sub.children) find(li, (e) => e.tag === 'button')[0].onclick();
assert.deepStrictEqual(ran, ['a', 'b', 'c']);
const toggle = find(rows[0], (e) => e.tag === 'button' && 'aria-expanded' in e.attrs)[0];
toggle.onclick();
assert.ok(!sub.classList.contains('hidden') && toggle.attrs['aria-expanded'] === 'true');
renderAttention({});
assert.strictEqual(find($('attention-list'), (e) => e.attrs && e.attrs['aria-expanded'] === 'true').length, 1, 'stays open after a reload');

const text = () => $('data-status-text').textContent;
setDataStatus(null); assert.strictEqual(text(), 'Memuat data…');
setDataStatus(false); assert.strictEqual(text(), 'Belum bisa diperiksa'); assert.ok($('data-status').classList.contains('fail'));
setDataStatus(true); assert.match(text(), /^Data dimuat \d\d:\d\d$/);
const loaded = text();
assert.strictEqual($('data-status-text-m').textContent, loaded, 'the narrow-screen copy says the same');
setDataStatus(false); setDataStatus(null); assert.strictEqual(text(), loaded); assert.ok(!$('data-status').classList.contains('fail'));
const wrap = fake('div'); wrap.dataset = {};
const body = { closest: () => wrap, firstChild: null };
emptyTable(body, 'Belum ada backup.'); assert.strictEqual(wrap.dataset.empty, 'Belum ada backup.');
body.firstChild = {}; emptyTable(body, 'Belum ada backup.'); assert.strictEqual(wrap.dataset.empty, '');
console.log('home-ok');
`
	cmd := exec.Command(node)
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "home-ok") {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
