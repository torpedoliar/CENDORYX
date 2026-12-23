package licenseserver

import (
	"encoding/json"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
)

// The offline screen shows what signing would produce before it signs, and says when the file
// is the old v2 format, and only then.
func TestUIOfflineSignPreviewsBeforeSigning(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	e := newDREnv(t, NewMemStore())
	h := e.h
	e.register(true) // a recorded server: 40 base + 10 extra seats
	e.issue(map[string]any{"action": "new", "seats": 40, "edition": "professional", "term": "annual", "months": 12})
	e.issue(map[string]any{"action": "seats", "seats": 10, "term": "annual", "months": 12})
	cust := Customer{ID: e.cust}
	h.advance(30 * time.Second)
	loginUnix := h.now.Unix()
	h.advance(30 * time.Second) // login and two signatures each need their own TOTP step
	request := func(id identity.Identity, version string) string {
		req, err := ExportOfflineRequest(id, version, h.now)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(req)
		return string(raw)
	}
	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	script := `
async function afterLogin(dom) {
  const { getEl } = dom;
  const note = getEl('offline-v2-note').classList;
  const preview = getEl('offline-preview');
  const text = () => preview.children.map((c) => c.textContent).join(' ');
  const result = getEl('offline-result').classList;
  await new Promise((r) => setTimeout(r, 200));
  await getEl('console-view').dispatch('click', { target: { closest: () => ({ dataset: { method: 'offline' }, disabled: false, focus() {} }) } });
  const fill = (request, seats) => {
    getEl('offline-customer').value = ` + strconv.Quote(cust.ID) + `;
    getEl('offline-req-json').value = request;
    getEl('offline-seats').value = seats;
    getEl('offline-edition').value = 'professional';
    getEl('offline-term').value = 'annual';
    getEl('offline-months').value = '12';
    getEl('offline-password').value = OP_PASS;
  };
  const click = async (unix) => {
    getEl('offline-totp').value = totp(OP_TOTP, unix);
    await getEl('offline-form').dispatch('submit');
  };
  const signTwoClicks = async (request, unix, expect) => {
    fill(request, '10');
    await click(unix);
    assert(!preview.classList.contains('hidden') && result.contains('hidden'), 'the first click must only preview: ' + getEl('alert-box').textContent);
    assert(text().includes(expect), 'preview: ' + text());
    await click(unix);
    assert(!result.contains('hidden'), 'no signed file: ' + getEl('alert-box').textContent);
    assert(preview.classList.contains('hidden'), 'preview must close after signing');
  };
  await signTwoClicks(` + strconv.Quote(request(newDRIdentity(t), "0.2.9")) + `, SERVER_UNIX + 30, 'format lama (v2)');
  assert(!note.contains('hidden'), 'a v2 file must be announced');
  await signTwoClicks(` + strconv.Quote(request(newDRIdentity(t), "0.3.0")) + `, SERVER_UNIX + 60, 'BELUM tercatat');
  assert(note.contains('hidden'), 'a v3 file must not be called v2');

  fill(` + strconv.Quote(request(e.id, "0.3.0")) + `, '60');
  await click(SERVER_UNIX + 90);
  for (const want of ['sudah tercatat', 'PAKET DASAR', 'DITAMBAHKAN', 'Paket dasar: 40 jatah', 'Tambahan jatah: 10 jatah', 'Paket dasar: 60 jatah', 'Hasil akhir: 70 jatah']) {
    assert(text().includes(want), 'preview lacks "' + want + '": ' + text());
  }
  await getEl('offline-form').dispatch('input', { target: getEl('offline-totp') });
  assert(!preview.classList.contains('hidden'), 'typing the code must keep the preview');
  await getEl('offline-form').dispatch('input', { target: getEl('offline-seats') });
  assert(preview.classList.contains('hidden'), 'changing a value must drop the preview');
  console.log('OFFLINE-UI-DONE');
  process.exit(0);
}
`
	cmd := exec.Command(node, "-e", script+"\n"+uiNodePrelude+registrationPanelScript, srv.URL, h.opEmail, h.opPass, h.opTOTP, strconv.FormatInt(loginUnix, 10))
	// Node exits 0 when an await never settles, so also require the last line.
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "OFFLINE-UI-DONE") {
		t.Fatalf("%v\n%s", err, out)
	}
}
