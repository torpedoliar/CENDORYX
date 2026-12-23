package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// TestSwitchPendingLicenseSavesConnectionAndPreservesRevoked verifies that switching
// an MDM instance's License Server URL to a server where the installation is registered
// but has no issued license yet (ErrLicensePending) persists the new connection instead
// of failing, and preserves any existing Revoked mark until a newer license is received.
func TestSwitchPendingLicenseSavesConnectionAndPreservesRevoked(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)
	h.now = time.Now().UTC().Truncate(time.Second)

	instPub, instPriv, instFP := newInstKeys(t)
	instID := newUUIDString()
	id := identity.Identity{ID: instID, PublicKey: instPub, PrivateKey: instPriv, Fingerprint: instFP}
	holder := new(identity.Holder)
	holder.Set(id)

	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	cRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Switch Pending Cust"}, op)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", cRec.Code, cRec.Body.String())
	}
	var cust Customer
	_ = json.Unmarshal(cRec.Body.Bytes(), &cust)
	regCode := "CDX-REG-SWTPD-00001"
	if _, err := h.store.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: cust.ID, CodeHash: sha256HexString(regCode), ExpiresAt: h.now.Add(time.Hour),
	}, h.now); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h.handler)
	defer srv.Close()

	if _, err := Register(ctx, srv.URL, regCode, h.authority.AuthorityFingerprint(), id, "0.2.9", h.now, h.authority.KeyRing()); err != nil {
		t.Fatalf("Register: %v", err)
	}

	t.Run("non-revoked switch saves pending connection", func(t *testing.T) {
		fdb := &fakeLifecycleDB{settings: map[string][]byte{}}
		lc := &Lifecycle{DB: fdb, Identity: holder, Ring: h.authority.KeyRing(), Version: "0.2.9"}
		if err := lc.ApplyWithOptions(ctx, "switch", srv.URL, "", nil, store.SettingsAudit{}, h.now, ApplyOptions{}); err != nil {
			t.Fatalf("switch while pending_license failed: %v", err)
		}
		st, err := lc.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if st.URL != srv.URL || st.LastResult != ResultPending || st.Unreachable || st.LastCheckIn == nil {
			t.Fatalf("unexpected status after switch while pending: %+v", st)
		}
	})

	t.Run("revoked switch preserves revoked flag while updating server URL", func(t *testing.T) {
		revAt := h.now.Add(-time.Minute)
		initConn, _ := json.Marshal(Connection{
			URL:           "https://old-ls.example",
			Revoked:       true,
			RevokedAt:     &revAt,
			RevokedReason: "void uji",
			LastResult:    ResultRevoked,
		})
		fdb := &fakeLifecycleDB{settings: map[string][]byte{statusKey: initConn}}
		lc := &Lifecycle{DB: fdb, Identity: holder, Ring: h.authority.KeyRing(), Version: "0.2.9"}
		if err := lc.ApplyWithOptions(ctx, "switch", srv.URL, "", nil, store.SettingsAudit{}, h.now, ApplyOptions{}); err != nil {
			t.Fatalf("switch while revoked + pending failed: %v", err)
		}
		st, err := lc.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if st.URL != srv.URL || !st.Revoked || st.LastResult != ResultRevoked || st.RevokedReason != "void uji" {
			t.Fatalf("expected URL updated and Revoked preserved, got %+v", st)
		}
	})

	t.Run("switch to fresh LS with foreign key rejects with ErrUntrustedAuthority instead of 404", func(t *testing.T) {
		foreignH := newTestHarness(t)
		foreignSrv := httptest.NewServer(foreignH.handler)
		defer foreignSrv.Close()

		fdb := &fakeLifecycleDB{settings: map[string][]byte{}}
		lc := &Lifecycle{DB: fdb, Identity: holder, Ring: h.authority.KeyRing(), Version: "0.2.9"}
		err := lc.ApplyWithOptions(ctx, "switch", foreignSrv.URL, "", nil, store.SettingsAudit{}, h.now, ApplyOptions{})
		if !errors.Is(err, ErrUntrustedAuthority) {
			t.Fatalf("switch to foreign LS = %v, want ErrUntrustedAuthority", err)
		}
		st, _ := lc.Status(ctx)
		if st.URL == foreignSrv.URL {
			t.Fatalf("failed switch must not overwrite connection URL")
		}
	})
}

// TestUIWizardAndGlobalDetailRefreshAndErrorTranslation exercises the real embedded app.js
// against an httptest server to verify: (1) an installation registered externally after
// login appears in the issue wizard without a manual page reload, (2) clicking a post-login
// global license row opens #license-detail, and (3) invalid TOTP errors render in Indonesian.
func TestUIWizardAndGlobalDetailRefreshAndErrorTranslation(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}

	ctx := context.Background()
	h := newTestHarness(t)
	h.now = time.Now().UTC().Truncate(time.Second)
	opCookie := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	cRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PostLogin UI Cust"}, opCookie)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("seed customer = %d %s", cRec.Code, cRec.Body.String())
	}
	var cust Customer
	_ = json.Unmarshal(cRec.Body.Bytes(), &cust)
	// Kode masuk Node memakai jendela waktu yang belum terpakai.
	h.advance(30 * time.Second)

	pub, _, fp := newInstKeys(t)
	instUUID := newUUIDString()
	regCode := "CDX-REG-LIVE1-00001"
	if _, err := h.store.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: cust.ID, CodeHash: sha256HexString(regCode), ExpiresAt: h.now.Add(time.Hour),
	}, h.now); err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	var issuedLicenseID string
	ctrlMux := http.NewServeMux()
	ctrlMux.HandleFunc("POST /__test/register-after-login", func(w http.ResponseWriter, r *http.Request) {
		if _, err := h.store.RedeemRegistrationCode(ctx, sha256HexString(regCode), RegistrationPayload{
			InstanceID: instUUID, PublicKey: pubB64, KeyFingerprint: fp, Name: "Late Reg Server",
		}, "10.0.0.5", h.now); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	ctrlMux.HandleFunc("POST /__test/issue-after-login", func(w http.ResponseWriter, r *http.Request) {
		h.advance(30 * time.Second)
		rec := h.do(http.MethodPost, "/v1/installations/"+instUUID+"/licenses", h.withOpStepUp(map[string]any{
			"seats": 12, "edition": "essential", "term": "annual", "months": 12,
		}), opCookie)
		if rec.Code != http.StatusCreated {
			http.Error(w, rec.Body.String(), rec.Code)
			return
		}
		var out IssuedLicense
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		issuedLicenseID = out.ID
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":` + strconv.Quote(issuedLicenseID) + `}`))
	})
	ctrlMux.Handle("/", h.handler)

	ctrlSrv := httptest.NewServer(ctrlMux)
	defer ctrlSrv.Close()

	auditScript := `
const CUST_ID = ` + strconv.Quote(cust.ID) + `;
async function afterLogin(dom) {
  const getEl = dom.getEl;
  function collectText(n) {
    if (!n) return '';
    return (n.textContent || '') + (n.children || []).map(collectText).join(' ');
  }

  // 1. Register installation externally AFTER login (state.installations does not have it yet).
  const regRes = await fetch(BASE + '/__test/register-after-login', { method: 'POST' });
  assert(regRes.status === 204, 'external registration helper failed: ' + regRes.status);

  // 2. Click Terbitkan Lisensi (#header-issue equivalent) without manual reload -> must refresh & list Late Reg Server.
  // DOM palsu tidak bisa memindahkan panel, jadi panel formulir dibuka di sini.
  getEl('tab-wizard').classList.remove('hidden');
  await getEl('console-view').dispatch('click', {
    target: { closest: () => ({ dataset: { go: 'issue' }, disabled: false }) },
  });
  await new Promise((r) => setTimeout(r, 150));

  const wizText = collectText(getEl('lw-body'));
  assert(wizText.includes('Late Reg Server'), 'wizard step 1 must show post-login registered installation without reload, got: ' + wizText);

  // 3. Issue license externally, navigate to #licenses, click global row -> must open #license-detail.
  const issRes = await fetch(BASE + '/__test/issue-after-login', { method: 'POST' });
  assert(issRes.status === 200, 'external issue helper failed: ' + issRes.status);
  const issued = await issRes.json();

  await getEl('console-view').dispatch('click', {
    target: { closest: () => ({ dataset: { tab: 'licenses' }, disabled: false }) },
  });
  await new Promise((r) => setTimeout(r, 150));

  const glBody = getEl('global-licenses-table').querySelector('tbody');
  assert(glBody.children.length >= 1, 'global licenses table must render post-login license');
  const codeBtn = glBody.children[0].children[0].children[0];
  assert(codeBtn && typeof codeBtn.onclick === 'function', 'global license code button must exist');
  await codeBtn.onclick({ stopPropagation() {} });
  await new Promise((r) => setTimeout(r, 150));

  assert(!getEl('license-detail').classList.contains('hidden'), 'openGlobalLicenseDetail must open #license-detail');
  assert(issued.id && issued.id.length > 10, 'issued id must be populated, got: ' + issued.id);
  const ldText = collectText(getEl('ld-grid'));
  assert(ldText.includes(issued.id), 'license detail must show issued license ID: ' + ldText);

  // 4. Open Void dialog and submit wrong TOTP -> error must be translated into Indonesian.
  assert(!getEl('ld-revoke-open').classList.contains('hidden'), 'revoke button visible in license detail');
  getEl('ld-revoke-open').onclick();
  getEl('void-reason').value = 'uji void terjemahan';
  getEl('void-password').value = OP_PASS;
  getEl('void-totp').value = '000000';
  getEl('void-confirm').checked = true;
  await getEl('void-form').dispatch('submit');
  // Teks yang terlihat: bagian "Detail" (kode teknis) tertutup sampai dibuka.
  const visible = (n) => (n.tagName === 'DETAILS' ? '' : (n.textContent || '') + (n.children || []).map(visible).join(' '));
  const modalErr = visible(getEl('void-modal-error')).trim();
  assert(modalErr.length > 0 && !getEl('void-modal-error').classList.contains('hidden'), 'void-modal-error must appear');
  assert(!/valid authenticator|HTTP \d+/i.test(modalErr), 'void error must be Indonesian without raw English/HTTP code, got: ' + modalErr);
  assert(/kode 6 angka/i.test(modalErr), 'void error must mention the 6-digit code, got: ' + modalErr);
  assert(/HTTP 4\d\d/.test(collectText(getEl('void-modal-error'))), 'technical code sits under Detail: ' + collectText(getEl('void-modal-error')));

  // Leave UI back on customer tab so uiNodePrelude follow-up checks see #reg-code-customer populated.
  await getEl('console-view').dispatch('click', {
    target: { closest: () => ({ dataset: { go: 'customer/' + CUST_ID }, disabled: false }) },
  });
  await new Promise((r) => setTimeout(r, 100));
  console.log('AUDIT-UI-OK');
}
`
	cmd := exec.Command(nodeBin, "-e", auditScript+"\n"+uiNodePrelude+registrationPanelScript, ctrlSrv.URL, h.opEmail, h.opPass, h.opTOTP, strconv.FormatInt(h.now.Unix(), 10))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("UI wizard/detail/error audit failed:\n%s\nerr: %v", string(out), err)
	}
}
