package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// Disaster recovery without internet: the License Server database is empty or restored from an
// old backup, while the MDM still holds a v3 set. A newly signed offline file must be installable.

type drEnv struct {
	t    *testing.T
	h    *testHarness
	st   Store
	op   *http.Cookie
	cust string
	id   identity.Identity
	db   *memLifecycleSetDB
	mdm  *Lifecycle
}

func newDRIdentity(t *testing.T) identity.Identity {
	t.Helper()
	pub, priv, fp := newInstKeys(t)
	return identity.Identity{ID: newUUIDString(), PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
}

func newDREnv(t *testing.T, st Store) *drEnv {
	t.Helper()
	h := newTestHarnessWithStore(t, st)
	e := &drEnv{t: t, h: h, st: st, op: h.signIn(h.opEmail, h.opPass, h.opTOTP), id: newDRIdentity(t), db: newMemLifecycleSetDB()}
	var c Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "DR Co"}, e.op).Body.Bytes(), &c)
	e.cust = c.ID
	holder := new(identity.Holder)
	holder.Set(e.id)
	e.mdm = &Lifecycle{DB: e.db, Identity: holder, Ring: h.authority.KeyRing(), Version: "0.3.0", noAutoCheckIn: true}
	return e
}

// signedSet is a set the same authority signed earlier, i.e. before the data loss.
func (e *drEnv) signedSet(seq int64) []byte {
	e.t.Helper()
	issued := e.h.now.Add(-time.Hour)
	exp := e.h.now.AddDate(1, 0, 0)
	_, raw, _, err := e.h.authority.SignLicenseV3(e.id.ID, e.id.Fingerprint, []license.Package{{
		PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 40, Edition: "professional", Term: "annual", IssuedAt: issued, ExpiresAt: &exp,
	}}, seq, issued)
	if err != nil {
		e.t.Fatal(err)
	}
	return raw
}

func (e *drEnv) importFile(raw []byte) error {
	return e.mdm.Apply(context.Background(), "import", "", "", raw, store.SettingsAudit{}, e.h.now)
}

func (e *drEnv) install(raw []byte) {
	e.t.Helper()
	if err := e.importFile(raw); err != nil {
		e.t.Fatalf("MDM import: %v", err)
	}
}

func (e *drEnv) installed() (format int, seq int64) {
	e.t.Helper()
	cur, err := e.db.GetInstalledLicenseSet(context.Background())
	if err != nil || cur == nil {
		e.t.Fatalf("installed set: %+v %v", cur, err)
	}
	return cur.FormatVersion, cur.Sequence
}

func (e *drEnv) request(id identity.Identity, version string) OfflineLicenseRequest {
	e.t.Helper()
	req, err := ExportOfflineRequest(id, version, e.h.now)
	if err != nil {
		e.t.Fatal(err)
	}
	return req
}

func (e *drEnv) sign(req any, extra map[string]any) *httptest.ResponseRecorder {
	e.t.Helper()
	body := map[string]any{"customer_id": e.cust, "request": req, "seats": 50, "edition": "professional", "term": "annual", "months": 12}
	for k, v := range extra {
		body[k] = v
	}
	return e.h.do(http.MethodPost, "/v1/offline/sign", e.h.withOpStepUp(body), e.op)
}

func (e *drEnv) signed(req OfflineLicenseRequest) []byte {
	e.t.Helper()
	rec := e.sign(req, nil)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("offline sign = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		License json.RawMessage `json:"license"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	return out.License
}

func (e *drEnv) refused(rec *httptest.ResponseRecorder, status int, code string) {
	e.t.Helper()
	var out struct {
		Error  string `json:"error"`  // plan errors
		Status string `json:"status"` // other errors
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != status || out.Error+out.Status != code {
		e.t.Fatalf("offline sign = %d %s, want %d %s", rec.Code, rec.Body.String(), status, code)
	}
}

func (e *drEnv) noInstallation(id string) {
	e.t.Helper()
	if inst, err := e.st.GetInstallation(context.Background(), id, e.h.now); !errors.Is(err, ErrNotFound) {
		e.t.Fatalf("a refused request left an installation behind: %+v %v", inst, err)
	}
}

// register + v3 check-in: the row a License Server holds for a connected 0.3.0 MDM.
func (e *drEnv) register(supportsV3 bool) {
	e.t.Helper()
	var rc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(e.h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": e.cust, "valid_minutes": 60}, e.op).Body.Bytes(), &rc)
	req, err := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: rc.Code, InstanceID: e.id.ID, PublicKey: base64.StdEncoding.EncodeToString(e.id.PublicKey),
		KeyFingerprint: e.id.Fingerprint, Name: "DR node", Timestamp: e.h.now.Format(time.RFC3339),
	}, e.id.PrivateKey)
	if err != nil {
		e.t.Fatal(err)
	}
	if r := e.h.do(http.MethodPost, "/v1/installations/register", req, nil); r.Code != http.StatusCreated {
		e.t.Fatalf("register = %d %s", r.Code, r.Body.String())
	}
	if !supportsV3 {
		return
	}
	if _, err := e.st.RecordCheckInWithCaps(context.Background(), CheckInPayload{InstanceID: e.id.ID, KeyFingerprint: e.id.Fingerprint, ServerVersion: "0.3.0"},
		"10.0.0.1", nil, &VerifiedLicenseCaps{LicenseFormats: []int{3}, SupportsV3: true}, e.h.now, nil, nil); err != nil {
		e.t.Fatal(err)
	}
}

// brokenReads fails installation lookups on demand, as a database outage would.
type brokenReads struct {
	Store
	fail *bool
}

func (b brokenReads) GetInstallation(ctx context.Context, id string, now time.Time) (Installation, error) {
	if *b.fail {
		return Installation{}, errors.New("database unavailable")
	}
	return b.Store.GetInstallation(ctx, id, now)
}

func runOfflineDRSuite(t *testing.T, newStore func(t *testing.T) Store) {
	t.Run("empty database", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		old := e.signedSet(7)
		e.install(old)
		e.install(e.signed(e.request(e.id, "0.3.0")))
		if format, seq := e.installed(); format != 3 || seq <= 7 {
			t.Fatalf("installed format %d sequence %d", format, seq)
		}
		if err := e.importFile(old); !errors.Is(err, license.ErrStaleSet) {
			t.Fatalf("replay of the pre-recovery set = %v, want stale", err)
		}
		inst, err := e.st.GetInstallation(context.Background(), e.id.ID, e.h.now)
		if err != nil || !inst.SupportsV3 || inst.CustomerID != e.cust {
			t.Fatalf("installation = %+v %v", inst, err)
		}
	})

	t.Run("old backup", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.register(true)
		if r := e.h.do(http.MethodPost, "/v1/installations/"+e.id.ID+"/licenses",
			e.h.withOpStepUp(map[string]any{"action": "new", "seats": 40, "edition": "professional", "term": "annual", "months": 12}), e.op); r.Code != http.StatusCreated {
			t.Fatalf("issue = %d %s", r.Code, r.Body.String())
		}
		e.install(e.signedSet(7))
		e.install(e.signed(e.request(e.id, "0.3.0")))
		if format, seq := e.installed(); format != 3 || seq <= 7 {
			t.Fatalf("installed format %d sequence %d", format, seq)
		}
	})

	t.Run("row without v3 support", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.register(false)
		e.install(e.signedSet(7))
		e.install(e.signed(e.request(e.id, "0.3.0")))
		if format, seq := e.installed(); format != 3 || seq <= 7 {
			t.Fatalf("installed format %d sequence %d", format, seq)
		}
	})

	t.Run("same request signed twice", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.install(e.signedSet(7))
		req := e.request(e.id, "0.3.0")
		first := e.signed(req)
		second := e.signed(req)
		e.install(first)
		_, seq1 := e.installed()
		e.install(second)
		if _, seq2 := e.installed(); seq2 <= seq1 {
			t.Fatalf("sequence %d -> %d", seq1, seq2)
		}
		if err := e.importFile(first); !errors.Is(err, license.ErrStaleSet) {
			t.Fatalf("first file after the second = %v, want stale", err)
		}
	})

	t.Run("second recovery", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.install(e.signedSet(e.h.now.Unix() - 3600)) // what an earlier recovery left on the MDM
		e.install(e.signed(e.request(e.id, "0.3.0")))
	})

	t.Run("refused plan leaves nothing", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		req := e.request(e.id, "0.3.0")
		e.refused(e.sign(req, map[string]any{"expected_plan_hash": "0000000000000000"}), http.StatusConflict, "plan_changed")
		e.noInstallation(e.id.ID)
		e.refused(e.sign(req, map[string]any{"seats": 0}), http.StatusBadRequest, "invalid_request")
		e.noInstallation(e.id.ID)
	})

	t.Run("database error", func(t *testing.T) {
		fail := false
		e := newDREnv(t, brokenReads{Store: newStore(t), fail: &fail})
		fail = true
		e.refused(e.sign(e.request(e.id, "0.3.0"), nil), http.StatusInternalServerError, "error")
		fail = false
		e.noInstallation(e.id.ID)
	})

	t.Run("guard: another key or customer", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.signed(e.request(e.id, "0.3.0"))
		intruder := newDRIdentity(t)
		intruder.ID = e.id.ID
		e.refused(e.sign(e.request(intruder, "0.3.0"), nil), http.StatusConflict, "rekey_required")
		var other Customer
		_ = json.Unmarshal(e.h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Other Co"}, e.op).Body.Bytes(), &other)
		e.refused(e.sign(e.request(e.id, "0.3.0"), map[string]any{"customer_id": other.ID}), http.StatusConflict, "rekey_required")
		unknown := newDRIdentity(t)
		rec := e.sign(e.request(unknown, "0.3.0"), map[string]any{"customer_id": newUUIDString()})
		e.refused(rec, http.StatusNotFound, "not_found")
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out["reason"] != "customer not found" {
			t.Fatalf("unknown customer message = %s", rec.Body.String())
		}
		e.noInstallation(unknown.ID)
	})

	t.Run("guard: old or unversioned MDM stays v2", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.install(e.signedSet(7))
		for _, version := range []string{"0.2.9", "", "dev"} {
			id := newDRIdentity(t)
			var lf license.File
			if err := json.Unmarshal(e.signed(e.request(id, version)), &lf); err != nil || lf.License.FormatVersion != 2 {
				t.Fatalf("version %q: format %d %v", version, lf.License.FormatVersion, err)
			}
		}
		raw := e.signed(e.request(e.id, "0.2.9"))
		if err := e.importFile(raw); !errors.Is(err, license.ErrDowngradeV2) {
			t.Fatalf("v2 file on a v3 MDM = %v, want downgrade refused", err)
		}
		if format, seq := e.installed(); format != 3 || seq != 7 {
			t.Fatalf("installed set changed: format %d sequence %d", format, seq)
		}
	})

	t.Run("guard: tampered or stale request", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		changed := e.request(e.id, "0.2.9")
		changed.ServerVersion = "0.3.0"
		e.refused(e.sign(changed, nil), http.StatusBadRequest, "invalid_request")
		expired := e.request(e.id, "0.3.0")
		e.h.advance(31 * 24 * time.Hour)
		e.op = e.h.signIn(e.h.opEmail, e.h.opPass, e.h.opTOTP)
		e.refused(e.sign(expired, nil), http.StatusBadRequest, "invalid_request")
		var extra map[string]any
		b, _ := json.Marshal(e.request(e.id, "0.3.0"))
		_ = json.Unmarshal(b, &extra)
		extra["installed_sequence"] = int64(^uint64(0) >> 1)
		e.refused(e.sign(extra, nil), http.StatusBadRequest, "invalid_request")
		e.noInstallation(e.id.ID)
	})

	t.Run("guard: a file signed for another key or instance", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.install(e.signedSet(7))
		otherKey := newDRIdentity(t)
		otherKey.ID = e.id.ID
		if err := e.importFile(e.signed(e.request(otherKey, "0.3.0"))); err == nil {
			t.Fatal("a set bound to another key was installed")
		}
		if err := e.importFile(e.signed(e.request(newDRIdentity(t), "0.3.0"))); err == nil {
			t.Fatal("another instance's set was installed")
		}
		if _, seq := e.installed(); seq != 7 {
			t.Fatalf("installed sequence = %d", seq)
		}
	})
}

func TestOfflineDRMem(t *testing.T) {
	runOfflineDRSuite(t, func(*testing.T) Store { return NewMemStore() })
}

func TestOfflineDRPG(t *testing.T) {
	runOfflineDRSuite(t, func(t *testing.T) Store {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		t.Cleanup(cancel)
		_, pool := testpg.CentralDB(t, ctx, true)
		return NewPGStore(pool)
	})
}

// issue is an online issue by an operator, as recorded before the data was restored.
func (e *drEnv) issue(body map[string]any) {
	e.t.Helper()
	if r := e.h.do(http.MethodPost, "/v1/installations/"+e.id.ID+"/licenses", e.h.withOpStepUp(body), e.op); r.Code != http.StatusCreated {
		e.t.Fatalf("issue %v = %d %s", body, r.Code, r.Body.String())
	}
}

type offlinePreviewResult struct {
	Known         bool         `json:"known"`
	FormatVersion int          `json:"format_version"`
	Plan          *LicensePlan `json:"plan"`
}

// preview asks what a signature would produce: no password, no TOTP.
func (e *drEnv) preview(req OfflineLicenseRequest, extra map[string]any) *httptest.ResponseRecorder {
	body := map[string]any{"customer_id": e.cust, "request": req, "seats": 50, "edition": "professional", "term": "annual", "months": 12, "preview": true}
	for k, v := range extra {
		body[k] = v
	}
	return e.h.do(http.MethodPost, "/v1/offline/sign", body, e.op)
}

func (e *drEnv) previewed(req OfflineLicenseRequest, extra map[string]any) offlinePreviewResult {
	e.t.Helper()
	rec := e.preview(req, extra)
	var out offlinePreviewResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		e.t.Fatalf("preview = %d %s", rec.Code, rec.Body.String())
	}
	return out
}

func (e *drEnv) totalSeats() (seats int) {
	e.t.Helper()
	pkgs, err := e.st.ListLicensePackages(context.Background(), e.id.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, p := range pkgs {
		if p.EndedAt == nil && p.Kind != license.PackageKindEdition {
			seats += p.Seats
		}
	}
	return seats
}

func runOfflineKnownServerSuite(t *testing.T, newStore func(t *testing.T) Store) {
	t.Run("pre-release 0.3.0 gets v3", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.install(e.signedSet(7))
		for _, version := range []string{"0.3.0-rc.1", "0.3.0-alpha"} {
			e.install(e.signed(e.request(e.id, version)))
			if format, _ := e.installed(); format != 3 {
				t.Fatalf("%s: format %d", version, format)
			}
		}
	})

	t.Run("40 base plus 10 extra", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.register(true)
		e.issue(map[string]any{"action": "new", "seats": 40, "edition": "professional", "term": "annual", "months": 12})
		e.issue(map[string]any{"action": "seats", "seats": 10, "term": "annual", "months": 12})
		req := e.request(e.id, "0.3.0")

		// The form changes the base package only, so typing the total over-licenses.
		wrong := e.previewed(req, map[string]any{"seats": 60})
		if !wrong.Known || wrong.FormatVersion != 3 || wrong.Plan.Action != "renew" || len(wrong.Plan.PackagesBefore) != 2 || wrong.Plan.After.SeatsTotal != 70 {
			t.Fatalf("preview = %+v", wrong.Plan)
		}
		if e.totalSeats() != 50 {
			t.Fatalf("preview changed the stored packages: %d seats", e.totalSeats())
		}

		right := e.previewed(req, map[string]any{"seats": 40})
		rec := e.sign(req, map[string]any{"seats": 40, "expected_plan_hash": right.Plan.PlanHash})
		if rec.Code != http.StatusCreated || right.Plan.After.SeatsTotal != 50 || e.totalSeats() != 50 {
			t.Fatalf("sign = %d %s, preview total %d, stored %d", rec.Code, rec.Body.String(), right.Plan.After.SeatsTotal, e.totalSeats())
		}
	})

	t.Run("edition package conflict", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		e.register(true)
		e.issue(map[string]any{"action": "new", "seats": 40, "edition": "essential", "term": "annual", "months": 12})
		e.issue(map[string]any{"action": "edition", "edition": "professional", "term": "annual", "months": 12})
		req := e.request(e.id, "0.3.0")
		before, _ := e.st.LatestLicenseSet(context.Background(), e.id.ID)
		for _, rec := range []*httptest.ResponseRecorder{e.preview(req, map[string]any{"seats": 40}), e.sign(req, map[string]any{"seats": 40})} {
			e.refused(rec, http.StatusConflict, "edition_package_conflict")
		}
		if after, _ := e.st.LatestLicenseSet(context.Background(), e.id.ID); after.Sequence != before.Sequence {
			t.Fatalf("refused request changed the set: %d -> %d", before.Sequence, after.Sequence)
		}
	})

	t.Run("format changed since the preview", func(t *testing.T) {
		// sign refuses the previewed format without spending the operator's code.
		changed := func(e *drEnv, req OfflineLicenseRequest, previewed, now int) {
			t.Helper()
			step := e.h.withOpStepUp(map[string]any{"seats": 50, "expected_format_version": previewed})
			e.refused(e.sign(req, step), http.StatusConflict, "plan_changed")
			step["expected_format_version"] = now
			if rec := e.sign(req, step); rec.Code != http.StatusCreated {
				t.Fatalf("sign with format %d = %d %s", now, rec.Code, rec.Body.String())
			}
		}

		// v2 -> v3: the old MDM was previewed, then the same server connected as 0.3.0.
		e := newDREnv(t, newStore(t))
		req := e.request(e.id, "0.2.9")
		if out := e.previewed(req, nil); out.FormatVersion != 2 {
			t.Fatalf("preview = %+v", out)
		}
		e.register(true)
		changed(e, req, 2, 3)

		// v3 -> v2: the record said v3, then the server checked in as an old MDM.
		e = newDREnv(t, newStore(t))
		e.register(true)
		req = e.request(e.id, "0.2.9")
		if out := e.previewed(req, nil); out.FormatVersion != 3 {
			t.Fatalf("preview = %+v", out)
		}
		if _, err := e.st.RecordCheckInWithCaps(context.Background(), CheckInPayload{InstanceID: e.id.ID, KeyFingerprint: e.id.Fingerprint, ServerVersion: "0.2.9"},
			"10.0.0.1", nil, nil, e.h.now, nil, nil); err != nil {
			t.Fatal(err)
		}
		changed(e, req, 3, 2)
	})

	t.Run("preview of an unknown server writes nothing", func(t *testing.T) {
		e := newDREnv(t, newStore(t))
		req := e.request(e.id, "0.3.0")
		if out := e.previewed(req, nil); out.Known || out.FormatVersion != 3 || out.Plan.After.SeatsTotal != 50 {
			t.Fatalf("preview = %+v", out)
		}
		e.noInstallation(e.id.ID)
		if out := e.previewed(e.request(e.id, "0.2.9"), nil); out.Known || out.FormatVersion != 2 {
			t.Fatalf("v2 preview = %+v", out)
		}
		e.noInstallation(e.id.ID)
	})
}

func TestOfflineKnownServerMem(t *testing.T) {
	runOfflineKnownServerSuite(t, func(*testing.T) Store { return NewMemStore() })
}

func TestOfflineKnownServerPG(t *testing.T) {
	runOfflineKnownServerSuite(t, func(t *testing.T) Store {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		t.Cleanup(cancel)
		_, pool := testpg.CentralDB(t, ctx, true)
		return NewPGStore(pool)
	})
}
