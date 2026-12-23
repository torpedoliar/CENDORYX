package licenseserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// The offline screen must say when the signed file is the old v2 format, and only then.
func TestUIOfflineSignSaysWhenTheFileIsV2(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	var cust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Offline UI"}, op).Body.Bytes(), &cust)
	h.advance(30 * time.Second)
	loginUnix := h.now.Unix()
	h.advance(30 * time.Second) // login and two signatures each need their own TOTP step
	request := func(version string) string {
		req, err := ExportOfflineRequest(newDRIdentity(t), version, h.now)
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
  await new Promise((r) => setTimeout(r, 200));
  await getEl('console-view').dispatch('click', { target: { closest: () => ({ dataset: { method: 'offline' }, disabled: false, focus() {} }) } });
  const sign = async (request, unix) => {
    getEl('offline-customer').value = ` + strconv.Quote(cust.ID) + `;
    getEl('offline-req-json').value = request;
    getEl('offline-seats').value = '10';
    getEl('offline-edition').value = 'professional';
    getEl('offline-term').value = 'annual';
    getEl('offline-months').value = '12';
    getEl('offline-password').value = OP_PASS;
    getEl('offline-totp').value = totp(OP_TOTP, unix);
    await getEl('offline-form').dispatch('submit');
    assert(!getEl('offline-result').classList.contains('hidden'), 'no signed file: ' + getEl('alert-box').textContent);
  };
  await sign(` + strconv.Quote(request("0.2.9")) + `, SERVER_UNIX + 30);
  assert(!note.contains('hidden'), 'a v2 file must be announced');
  await sign(` + strconv.Quote(request("0.3.0")) + `, SERVER_UNIX + 60);
  assert(note.contains('hidden'), 'a v3 file must not be called v2');
  process.exit(0);
}
`
	cmd := exec.Command(node, "-e", script+"\n"+uiNodePrelude+registrationPanelScript, srv.URL, h.opEmail, h.opPass, h.opTOTP, strconv.FormatInt(loginUnix, 10))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
