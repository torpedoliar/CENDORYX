package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

func seedA5Installation(t *testing.T, st Store, authMgr *Authority, custID, actorID, actorEmail, name, version string, term string, expiresAt *time.Time, now time.Time) (identity.Identity, IssuedLicense) {
	t.Helper()
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{
		ID:          newUUIDString(),
		PublicKey:   pub,
		PrivateKey:  priv,
		Fingerprint: fp,
	}
	req, err := SignOfflineRequest(OfflineRequestPayload{
		InstanceID:     id.ID,
		PublicKey:      base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp,
		Name:           name,
		Platform:       "linux",
		ServerVersion:  version,
		Timestamp:      now.UTC().Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	lf, raw, kid, err := authMgr.SignLicenseV2(id.ID, fp, 25, "enterprise", term, 12, 12, now)
	if err != nil {
		t.Fatal(err)
	}
	if expiresAt != nil {
		lf.License.ExpiresAt = expiresAt
	}
	_, lic, err := st.UpsertOfflineInstallationAndLicense(context.Background(), custID, req, IssuedLicense{
		InstallationID:   id.ID,
		KeyID:            kid,
		FormatVersion:    2,
		Seats:            lf.License.Seats,
		Edition:          lf.License.Edition,
		Term:             lf.License.Term,
		IssuedAt:         lf.License.IssuedAt,
		ExpiresAt:        lf.License.ExpiresAt,
		MaintenanceUntil: lf.License.MaintenanceUntil,
		SignedFile:       raw,
		IssuedBy:         actorID,
	}, actorID, actorEmail, now)
	if err != nil {
		t.Fatal(err)
	}
	return id, lic
}

func TestCheckInTrustCapsHeaderN1Compatible(t *testing.T) {
	runCheckInTrustCapsParity(t, NewMemStore())
}

func runCheckInTrustCapsParity(t *testing.T, st Store) {
	t.Helper()
	h := newTestHarnessWithStore(t, st)
	ctx := context.Background()
	opRec, err := st.GetOperatorByEmail(ctx, h.opEmail)
	if err != nil {
		t.Fatal(err)
	}
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	custRes := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PT Trust Caps"}, op)
	if custRes.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", custRes.Code, custRes.Body.String())
	}
	var cust Customer
	_ = json.Unmarshal(custRes.Body.Bytes(), &cust)

	instID, _ := seedA5Installation(t, st, h.authority, cust.ID, opRec.ID, h.opEmail, "MDM Trust", "0.3.0", "annual", nil, h.now)
	srv := httptest.NewServer(h.handler)
	defer srv.Close()

	// 1. New MDM sends signed trust caps via headers (unsorted + duplicate key IDs normalized on server).
	ring := h.authority.KeyRing()
	ring["k2"] = append(ed25519.PublicKey(nil), ring["k1"]...)
	ts := h.now.Format(time.RFC3339)
	ciReq, err := SignCheckIn(CheckInPayload{
		InstanceID:     instID.ID,
		KeyFingerprint: instID.Fingerprint,
		ServerVersion:  "0.3.0",
		Nonce:          "nonce-1234",
		Timestamp:      ts,
	}, instID.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	capsHdr, sigHdr, err := SignTrustCapsHeaders(TrustCapsPayload{
		InstanceID:      instID.ID,
		Nonce:           "nonce-1234",
		Timestamp:       ts,
		TrustedKeyIDs:   []string{"k2", "k1", "k1"},
		TrustSource:     "embedded",
		OverrideIgnored: true,
	}, instID.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	rawBody, _ := json.Marshal(ciReq)
	httpReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/installations/checkin", strings.NewReader(string(rawBody)))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(HeaderTrustCaps, capsHdr)
	httpReq.Header.Set(HeaderTrustCapsSig, sigHdr)
	httpResp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatal(err)
	}
	httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("signed trust-cap check-in = %d, want 200", httpResp.StatusCode)
	}
	inst, err := st.GetInstallation(ctx, instID.ID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if inst.TrustedKeysAt == nil || inst.TrustSource != "embedded" || len(inst.TrustedKeyIDs) != 2 || inst.TrustedKeyIDs[0] != "k1" || inst.TrustedKeyIDs[1] != "k2" {
		t.Fatalf("persisted trust caps = ids:%v src:%q at:%v", inst.TrustedKeyIDs, inst.TrustSource, inst.TrustedKeysAt)
	}

	// 2. Tampered signature or mismatched nonce is rejected 401 without DB mutation.
	badSigReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/installations/checkin", strings.NewReader(string(rawBody)))
	badSigReq.Header.Set("Content-Type", "application/json")
	badSigReq.Header.Set(HeaderTrustCaps, capsHdr)
	badSigReq.Header.Set(HeaderTrustCapsSig, base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)))
	badResp, err := http.DefaultClient.Do(badSigReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tampered trust-cap sig = %d, want 401", badResp.StatusCode)
	}

	replayCaps, replaySig, _ := SignTrustCapsHeaders(TrustCapsPayload{
		InstanceID:    instID.ID,
		Nonce:         "different-nonce",
		Timestamp:     ts,
		TrustedKeyIDs: []string{"k1"},
		TrustSource:   "embedded",
	}, instID.PrivateKey)
	replayReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/installations/checkin", strings.NewReader(string(rawBody)))
	replayReq.Header.Set("Content-Type", "application/json")
	replayReq.Header.Set(HeaderTrustCaps, replayCaps)
	replayReq.Header.Set(HeaderTrustCapsSig, replaySig)
	replayResp, err := http.DefaultClient.Do(replayReq)
	if err != nil {
		t.Fatal(err)
	}
	replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("nonce-mismatch trust-cap = %d, want 401", replayResp.StatusCode)
	}

	// 3. N-1 MDM check-in (no trust-cap headers) succeeds 200 and clears trusted_keys_at to NULL.
	n1Req, _ := SignCheckIn(CheckInPayload{
		InstanceID:     instID.ID,
		KeyFingerprint: instID.Fingerprint,
		ServerVersion:  "0.2.9",
		Nonce:          "nonce-n1",
		Timestamp:      ts,
	}, instID.PrivateKey)
	n1Body, _ := json.Marshal(n1Req)
	n1HTTP, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/installations/checkin", strings.NewReader(string(n1Body)))
	n1HTTP.Header.Set("Content-Type", "application/json")
	n1Resp, err := http.DefaultClient.Do(n1HTTP)
	if err != nil {
		t.Fatal(err)
	}
	n1Resp.Body.Close()
	if n1Resp.StatusCode != http.StatusOK {
		t.Fatalf("N-1 check-in = %d, want 200", n1Resp.StatusCode)
	}
	afterN1, err := st.GetInstallation(ctx, instID.ID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if afterN1.TrustedKeysAt != nil || len(afterN1.TrustedKeyIDs) != 0 || afterN1.TrustSource != "" {
		t.Fatalf("N-1 check-in should clear trust caps, got ids:%v src:%q at:%v", afterN1.TrustedKeyIDs, afterN1.TrustSource, afterN1.TrustedKeysAt)
	}

	// 4. Releases endpoint also accepts and persists trust caps via authenticated headers.
	if _, err := FetchAvailableReleasesWithTrustCaps(ctx, srv.URL, instID, release.ProductCendoryx, "0.3.0", h.now, TrustCapsSpec{
		Ring:   ring,
		Source: "embedded",
	}); err != nil {
		t.Fatalf("FetchAvailableReleasesWithTrustCaps: %v", err)
	}
	afterRel, err := st.GetInstallation(ctx, instID.ID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if afterRel.TrustedKeysAt == nil || afterRel.TrustSource != "embedded" || len(afterRel.TrustedKeyIDs) != 2 {
		t.Fatalf("release endpoint trust caps = ids:%v src:%q at:%v", afterRel.TrustedKeyIDs, afterRel.TrustSource, afterRel.TrustedKeysAt)
	}

	// 5. Simulated N-1 Central server (strict DisallowUnknownFields JSON body, ignores X-Cendoryx-* headers)
	// accepts CheckInWithTrustCaps from new MDM without error.
	n1Central := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CheckInRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			http.Error(w, "unknown field: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := VerifyCheckIn(req, base64.StdEncoding.EncodeToString(instID.PublicKey), h.now); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		resp := CheckInResponse{Status: "ok", CheckedInAt: h.now}
		_ = h.authority.signCheckInResponse(req, &resp)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer n1Central.Close()
	if _, err := CheckInWithTrustCaps(ctx, n1Central.URL, instID, CheckInPayload{
		ServerVersion: "0.3.0",
		Timestamp:     ts,
	}, h.authority.KeyRing(), TrustCapsSpec{Ring: ring, Source: "embedded"}); err != nil {
		t.Fatalf("new MDM CheckInWithTrustCaps against N-1 Central failed: %v", err)
	}
}

func TestReadinessRejectsVersionOnlyWithoutKeyCap(t *testing.T) {
	runReadinessRejectsVersionOnlyParity(t, NewMemStore())
}

func runReadinessRejectsVersionOnlyParity(t *testing.T, st Store) {
	t.Helper()
	h := newTestHarnessWithStore(t, st)
	ctx := context.Background()
	ownerOp, err := st.GetOperatorByEmail(ctx, h.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	h.advance(30 * time.Second)

	// Create active customer and a second customer (later deactivated after seeding).
	var activeCust, inactiveCust Customer
	r1 := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Active Cust"}, ownerCookie)
	_ = json.Unmarshal(r1.Body.Bytes(), &activeCust)
	r2 := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Inactive Cust"}, ownerCookie)
	_ = json.Unmarshal(r2.Body.Bytes(), &inactiveCust)
	ignoredInactive, _ := seedA5Installation(t, st, h.authority, inactiveCust.ID, ownerOp.ID, h.ownerEmail, "InactiveCustInst", "0.1.0", "annual", nil, h.now)
	_ = ignoredInactive
	inactiveFlag := false
	_, _ = st.UpdateCustomer(ctx, inactiveCust.ID, CustomerInput{Name: inactiveCust.Name, Active: &inactiveFlag}, ownerOp.ID, h.ownerEmail, h.now)

	// Prepare staged k2 requiring min_mdm_version = 0.3.0.
	totpCode, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	prepRes := h.do(http.MethodPost, "/v1/authority-keys/prepare", map[string]any{
		"password":        h.ownerPass,
		"totp_code":       totpCode,
		"min_mdm_version": "0.3.0",
	}, ownerCookie)
	if prepRes.Code != http.StatusCreated {
		t.Fatalf("prepare k2 = %d %s", prepRes.Code, prepRes.Body.String())
	}

	// Install 1 (active customer): high server_version (9.9.9) but trusted_key_ids only has ["k1"].
	highVerNoKey, _ := seedA5Installation(t, st, h.authority, activeCust.ID, ownerOp.ID, h.ownerEmail, "HighVerNoKey", "9.9.9", "annual", nil, h.now)
	if _, err := st.RecordCheckInWithTrustCaps(ctx, CheckInPayload{
		InstanceID:     highVerNoKey.ID,
		KeyFingerprint: highVerNoKey.Fingerprint,
		ServerVersion:  "9.9.9",
		Timestamp:      h.now.Format(time.RFC3339),
	}, "10.0.0.1", &VerifiedTrustCaps{TrustedKeyIDs: []string{"k1"}, TrustSource: "embedded"}, h.now); err != nil {
		t.Fatal(err)
	}

	// Install 2 (active customer): reports k2 but trust_source="override" -> still not_trusted.
	overrideKey, _ := seedA5Installation(t, st, h.authority, activeCust.ID, ownerOp.ID, h.ownerEmail, "OverrideTrust", "0.3.0", "perpetual", nil, h.now)
	if _, err := st.RecordCheckInWithTrustCaps(ctx, CheckInPayload{
		InstanceID:     overrideKey.ID,
		KeyFingerprint: overrideKey.Fingerprint,
		ServerVersion:  "0.3.0",
		Timestamp:      h.now.Format(time.RFC3339),
	}, "10.0.0.2", &VerifiedTrustCaps{TrustedKeyIDs: []string{"k1", "k2"}, TrustSource: "override"}, h.now); err != nil {
		t.Fatal(err)
	}

	// Install 3 (active customer): reports k2 + embedded, but version 0.2.0 < min_mdm_version 0.3.0 -> not_trusted.
	lowVerWithKey, _ := seedA5Installation(t, st, h.authority, activeCust.ID, ownerOp.ID, h.ownerEmail, "LowVerWithKey", "0.2.0", "annual", nil, h.now)
	if _, err := st.RecordCheckInWithTrustCaps(ctx, CheckInPayload{
		InstanceID:     lowVerWithKey.ID,
		KeyFingerprint: lowVerWithKey.Fingerprint,
		ServerVersion:  "0.2.0",
		Timestamp:      h.now.Format(time.RFC3339),
	}, "10.0.0.3", &VerifiedTrustCaps{TrustedKeyIDs: []string{"k1", "k2"}, TrustSource: "embedded"}, h.now); err != nil {
		t.Fatal(err)
	}

	// Install 4 (revoked license): must be ignored by readiness gate.
	ignoredRevoked, revLic := seedA5Installation(t, st, h.authority, activeCust.ID, ownerOp.ID, h.ownerEmail, "RevokedInst", "0.1.0", "annual", nil, h.now)
	_ = ignoredRevoked
	if _, err := st.RevokeLicense(ctx, revLic.ID, "test revoke", h.authority.SignLicenseV3, ownerOp.ID, h.ownerEmail, h.now); err != nil {
		t.Fatal(err)
	}

	rdyRes := h.do(http.MethodGet, "/v1/authority-keys/k2/readiness", nil, ownerCookie)
	if rdyRes.Code != http.StatusOK {
		t.Fatalf("GET readiness = %d %s", rdyRes.Code, rdyRes.Body.String())
	}
	var rdy AuthorityKeyReadiness
	_ = json.Unmarshal(rdyRes.Body.Bytes(), &rdy)
	if rdy.ReadyToActivate || rdy.Counts.TotalEvaluated != 3 || rdy.Counts.NotTrusted != 3 || rdy.Counts.Ready != 0 {
		t.Fatalf("readiness unexpected: %+v", rdy)
	}

	// Now bring all 3 active installations up to k2 + embedded + >= 0.3.0.
	for _, id := range []identity.Identity{highVerNoKey, overrideKey, lowVerWithKey} {
		if _, err := st.RecordCheckInWithTrustCaps(ctx, CheckInPayload{
			InstanceID:     id.ID,
			KeyFingerprint: id.Fingerprint,
			ServerVersion:  "0.3.0",
			Timestamp:      h.now.Format(time.RFC3339),
		}, "10.0.0.9", &VerifiedTrustCaps{TrustedKeyIDs: []string{"k1", "k2"}, TrustSource: "embedded"}, h.now); err != nil {
			t.Fatal(err)
		}
	}
	rdyRes2 := h.do(http.MethodGet, "/v1/authority-keys/k2/readiness", nil, ownerCookie)
	var rdy2 AuthorityKeyReadiness
	_ = json.Unmarshal(rdyRes2.Body.Bytes(), &rdy2)
	if !rdy2.ReadyToActivate || rdy2.Counts.Ready != 3 || len(rdy2.Blockers) != 0 {
		t.Fatalf("expected fleet ready, got %+v", rdy2)
	}
}

func TestActivateBlocksOfflineAndN1UnlessForcedWithReason(t *testing.T) {
	runActivateBlocksOfflineAndN1Parity(t, NewMemStore())
}

func runActivateBlocksOfflineAndN1Parity(t *testing.T, st Store) {
	t.Helper()
	h := newTestHarnessWithStore(t, st)
	ctx := context.Background()
	ownerOp, err := st.GetOperatorByEmail(ctx, h.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	h.advance(30 * time.Second)

	var cust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Mixed Fleet"}, ownerCookie).Body.Bytes(), &cust)

	// Prepare k2.
	totp1, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if res := h.do(http.MethodPost, "/v1/authority-keys/prepare", map[string]any{
		"password": h.ownerPass, "totp_code": totp1,
	}, ownerCookie); res.Code != http.StatusCreated {
		t.Fatalf("prepare k2 = %d %s", res.Code, res.Body.String())
	}

	// 1. Ready installation.
	readyID, _ := seedA5Installation(t, st, h.authority, cust.ID, ownerOp.ID, h.ownerEmail, "ReadyMDM", "0.3.0", "annual", nil, h.now)
	_, _ = st.RecordCheckInWithTrustCaps(ctx, CheckInPayload{InstanceID: readyID.ID, KeyFingerprint: readyID.Fingerprint, ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339)}, "10.0.1.1", &VerifiedTrustCaps{TrustedKeyIDs: []string{"k1", "k2"}, TrustSource: "embedded"}, h.now)

	// 2. N-1 installation (checked in with nil trust caps).
	n1ID, _ := seedA5Installation(t, st, h.authority, cust.ID, ownerOp.ID, h.ownerEmail, "N1MDM", "0.2.0", "annual", nil, h.now)
	_, _ = st.RecordCheckInWithTrustCaps(ctx, CheckInPayload{InstanceID: n1ID.ID, KeyFingerprint: n1ID.Fingerprint, ServerVersion: "0.2.0", Timestamp: h.now.Format(time.RFC3339)}, "10.0.1.2", nil, h.now)

	// 3. Stale installation (>72h old check-in).
	staleTime := h.now.Add(-80 * time.Hour)
	staleID, _ := seedA5Installation(t, st, h.authority, cust.ID, ownerOp.ID, h.ownerEmail, "StaleMDM", "0.3.0", "annual", nil, staleTime)
	_, _ = st.RecordCheckInWithTrustCaps(ctx, CheckInPayload{InstanceID: staleID.ID, KeyFingerprint: staleID.Fingerprint, ServerVersion: "0.3.0", Timestamp: staleTime.Format(time.RFC3339)}, "10.0.1.3", &VerifiedTrustCaps{TrustedKeyIDs: []string{"k1", "k2"}, TrustSource: "embedded"}, staleTime)

	// 4. Offline air-gapped installation (never checked in).
	_, _ = seedA5Installation(t, st, h.authority, cust.ID, ownerOp.ID, h.ownerEmail, "AirgapMDM", "0.3.0", "perpetual", nil, h.now)

	// Default activation (force=false) must fail 409 fleet_not_ready.
	h.advance(30 * time.Second)
	totp2, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	blockRes := h.do(http.MethodPost, "/v1/authority-keys/k2/activate", map[string]any{
		"password":  h.ownerPass,
		"totp_code": totp2,
	}, ownerCookie)
	if blockRes.Code != http.StatusConflict {
		t.Fatalf("activate without force = %d %s, want 409", blockRes.Code, blockRes.Body.String())
	}
	var blockBody struct {
		Status   string                  `json:"status"`
		Counts   ReadinessCounts         `json:"counts"`
		Blockers []ReadinessInstallation `json:"blockers"`
	}
	_ = json.Unmarshal(blockRes.Body.Bytes(), &blockBody)
	if blockBody.Status != "fleet_not_ready" || blockBody.Counts.Ready != 1 || blockBody.Counts.NMinus1OrStale != 2 || blockBody.Counts.OfflineUnverified != 1 || len(blockBody.Blockers) != 3 {
		t.Fatalf("unexpected 409 body: %+v", blockBody)
	}
	if h.authority.ActiveKeyID() != "k1" {
		t.Fatalf("ActiveKeyID changed on blocked activation: %s", h.authority.ActiveKeyID())
	}

	// force=true with empty force_reason must fail 400.
	h.advance(30 * time.Second)
	totp3, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	emptyReasonRes := h.do(http.MethodPost, "/v1/authority-keys/k2/activate", map[string]any{
		"password":     h.ownerPass,
		"totp_code":    totp3,
		"force":        true,
		"force_reason": "   ",
	}, ownerCookie)
	if emptyReasonRes.Code != http.StatusBadRequest {
		t.Fatalf("force without reason = %d %s, want 400", emptyReasonRes.Code, emptyReasonRes.Body.String())
	}

	// force=true with non-empty force_reason succeeds and writes detailed audit.
	h.advance(30 * time.Second)
	totp4, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	forceRes := h.do(http.MethodPost, "/v1/authority-keys/k2/activate", map[string]any{
		"password":     h.ownerPass,
		"totp_code":    totp4,
		"force":        true,
		"force_reason": "Offline release distributed via USB courier",
	}, ownerCookie)
	if forceRes.Code != http.StatusOK {
		t.Fatalf("forced activate = %d %s, want 200", forceRes.Code, forceRes.Body.String())
	}
	if h.authority.ActiveKeyID() != "k2" {
		t.Fatalf("ActiveKeyID = %s, want k2", h.authority.ActiveKeyID())
	}

	audits, err := st.ListAudit(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	var foundActivate bool
	for _, a := range audits {
		if a.Action == "authority_key.activate" && a.TargetID == "k2" {
			foundActivate = true
			// PG stores jsonb with normalized spacing; parse instead of substring-match.
			var det struct {
				Forced      bool   `json:"forced"`
				ForceReason string `json:"force_reason"`
				Readiness   struct {
					OfflineUnverified int `json:"offline_unverified"`
				} `json:"readiness_counts"`
			}
			if err := json.Unmarshal(a.Details, &det); err != nil {
				t.Fatalf("activate audit details not JSON: %v %s", err, string(a.Details))
			}
			if !det.Forced || det.ForceReason != "Offline release distributed via USB courier" || det.Readiness.OfflineUnverified != 1 {
				t.Fatalf("activate audit missing forced/snapshot details: %s", string(a.Details))
			}
		}
	}
	if !foundActivate {
		t.Fatal("missing authority_key.activate audit entry")
	}
}

func TestTwoStageRotationRollbackAndIrreversibleRevoke(t *testing.T) {
	runTwoStageRotationRollbackAndRevokeParity(t, NewMemStore())
}

func runTwoStageRotationRollbackAndRevokeParity(t *testing.T, st Store) {
	t.Helper()
	h := newTestHarnessWithStore(t, st)
	ctx := context.Background()
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	h.advance(30 * time.Second)

	// 1. Prepare staged k2 -> k1 stays active and continues signing; k2 has no priv in memory.
	totp1, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	prepRes := h.do(http.MethodPost, "/v1/authority-keys/prepare", map[string]any{
		"password": h.ownerPass, "totp_code": totp1,
	}, ownerCookie)
	if prepRes.Code != http.StatusCreated {
		t.Fatalf("prepare k2 = %d %s", prepRes.Code, prepRes.Body.String())
	}
	var prepBody struct {
		KeyID               string `json:"key_id"`
		State               string `json:"state"`
		Active              bool   `json:"active"`
		EmbeddedLicenseKeys string `json:"embedded_license_keys"`
	}
	_ = json.Unmarshal(prepRes.Body.Bytes(), &prepBody)
	if prepBody.KeyID != "k2" || prepBody.State != KeyStateStaged || prepBody.Active {
		t.Fatalf("unexpected prepared k2: %+v", prepBody)
	}
	if !strings.Contains(prepBody.EmbeddedLicenseKeys, "k1:") || !strings.Contains(prepBody.EmbeddedLicenseKeys, "k2:") {
		t.Fatalf("snippet missing k1/k2: %q", prepBody.EmbeddedLicenseKeys)
	}
	if _, err := license.ParseKeyRing(prepBody.EmbeddedLicenseKeys); err != nil {
		t.Fatalf("snippet failed ParseKeyRing: %v", err)
	}
	if h.authority.ActiveKeyID() != "k1" {
		t.Fatalf("ActiveKeyID = %s, want k1", h.authority.ActiveKeyID())
	}

	// Reload from store: loadAll must clear priv in memory for staged k2.
	reloaded1, err := LoadOrInitAuthority(ctx, st, h.box, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded1.keys["k2"].priv != nil {
		t.Fatal("staged key k2 retained plaintext private key in memory after loadAll")
	}

	instID := newUUIDString()
	fp := strings.Repeat("a", 64)
	_, rawK1, kid1, err := reloaded1.SignLicenseV2(instID, fp, 10, "enterprise", "annual", 12, 0, h.now)
	if err != nil || kid1 != "k1" {
		t.Fatalf("SignLicenseV2 during staged phase = kid:%s err:%v", kid1, err)
	}

	// 2. Prepare k3 and abort it via /retire (staged -> retired).
	h.advance(30 * time.Second)
	totp2, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	prepK3 := h.do(http.MethodPost, "/v1/authority-keys/prepare", map[string]any{"password": h.ownerPass, "totp_code": totp2}, ownerCookie)
	if prepK3.Code != http.StatusCreated {
		t.Fatalf("prepare k3 = %d", prepK3.Code)
	}
	h.advance(30 * time.Second)
	totp3, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	retK3 := h.do(http.MethodPost, "/v1/authority-keys/k3/retire", map[string]any{"password": h.ownerPass, "totp_code": totp3}, ownerCookie)
	if retK3.Code != http.StatusOK {
		t.Fatalf("retire staged k3 = %d %s", retK3.Code, retK3.Body.String())
	}
	if k3Info, ok := h.authority.GetKey("k3"); !ok || k3Info.State != KeyStateRetired || k3Info.Active {
		t.Fatalf("k3 after retire = %+v", k3Info)
	}

	// 3. Activate k2 (empty fleet -> ready), verify signing switches to k2 and k1 becomes retired.
	h.advance(30 * time.Second)
	totp4, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	actK2 := h.do(http.MethodPost, "/v1/authority-keys/k2/activate", map[string]any{"password": h.ownerPass, "totp_code": totp4}, ownerCookie)
	if actK2.Code != http.StatusOK {
		t.Fatalf("activate k2 = %d %s", actK2.Code, actK2.Body.String())
	}
	if h.authority.ActiveKeyID() != "k2" {
		t.Fatalf("ActiveKeyID = %s, want k2", h.authority.ActiveKeyID())
	}
	_, rawK2, kid2, err := h.authority.SignLicenseV2(instID, fp, 10, "enterprise", "annual", 12, 0, h.now)
	if err != nil || kid2 != "k2" {
		t.Fatalf("SignLicenseV2 after k2 activate = kid:%s err:%v", kid2, err)
	}
	if _, err := license.VerifyForInstallation(rawK1, h.authority.KeyRing(), instID, fp); err != nil {
		t.Fatalf("old k1 license failed verification after k2 activation: %v", err)
	}
	if _, err := license.VerifyForInstallation(rawK2, h.authority.KeyRing(), instID, fp); err != nil {
		t.Fatalf("new k2 license failed verification: %v", err)
	}

	// 4. Rollback active key from k2 back to retired k1.
	h.advance(30 * time.Second)
	totp5, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	rbK1 := h.do(http.MethodPost, "/v1/authority-keys/k1/activate", map[string]any{"password": h.ownerPass, "totp_code": totp5}, ownerCookie)
	if rbK1.Code != http.StatusOK {
		t.Fatalf("rollback to k1 = %d %s", rbK1.Code, rbK1.Body.String())
	}
	if h.authority.ActiveKeyID() != "k1" {
		t.Fatalf("ActiveKeyID after rollback = %s, want k1", h.authority.ActiveKeyID())
	}
	_, _, kidRB, err := h.authority.SignLicenseV2(instID, fp, 10, "enterprise", "annual", 12, 0, h.now)
	if err != nil || kidRB != "k1" {
		t.Fatalf("SignLicenseV2 after rollback = kid:%s err:%v", kidRB, err)
	}

	// 5. Revoking active key k1 is rejected 409; revoking retired k2 is irreversible.
	h.advance(30 * time.Second)
	totp6, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	revActive := h.do(http.MethodPost, "/v1/authority-keys/k1/revoke", map[string]any{"password": h.ownerPass, "totp_code": totp6}, ownerCookie)
	if revActive.Code != http.StatusConflict {
		t.Fatalf("revoke active k1 = %d %s, want 409", revActive.Code, revActive.Body.String())
	}

	h.advance(30 * time.Second)
	totp7, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	revK2 := h.do(http.MethodPost, "/v1/authority-keys/k2/revoke", map[string]any{
		"password": h.ownerPass, "totp_code": totp7, "reason": "compromised build runner",
	}, ownerCookie)
	if revK2.Code != http.StatusOK {
		t.Fatalf("revoke retired k2 = %d %s", revK2.Code, revK2.Body.String())
	}
	if h.authority.keys["k2"].priv != nil {
		t.Fatal("revoked key k2 must have nil priv in memory")
	}
	if _, ok := h.authority.KeyRing().Lookup("k2"); ok {
		t.Fatal("Authority.KeyRing() must exclude revoked key k2")
	}
	if strings.Contains(h.authority.EmbeddedKeysSnippet(), "k2:") {
		t.Fatal("EmbeddedKeysSnippet() must exclude revoked key k2")
	}

	// Reload from store: revoked key still has nil priv and is excluded from KeyRing.
	reloaded2, err := LoadOrInitAuthority(ctx, st, h.box, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded2.keys["k2"].priv != nil {
		t.Fatal("reloaded revoked key k2 must have nil priv in memory")
	}
	if _, ok := reloaded2.KeyRing().Lookup("k2"); ok {
		t.Fatal("reloaded Authority.KeyRing() must exclude revoked key k2")
	}

	// Reactivating or retiring revoked k2 fails permanently with 409.
	h.advance(30 * time.Second)
	totp8, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	reactivateRevoked := h.do(http.MethodPost, "/v1/authority-keys/k2/activate", map[string]any{"password": h.ownerPass, "totp_code": totp8}, ownerCookie)
	if reactivateRevoked.Code != http.StatusConflict {
		t.Fatalf("activate revoked k2 = %d %s, want 409", reactivateRevoked.Code, reactivateRevoked.Body.String())
	}
}

func TestRecoveryPackPreservesKeyStates(t *testing.T) {
	runRecoveryPackPreservesKeyStatesParity(t, NewMemStore())
}

func runRecoveryPackPreservesKeyStatesParity(t *testing.T, st Store) {
	t.Helper()
	h := newTestHarnessWithStore(t, st)
	ctx := context.Background()
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	h.advance(30 * time.Second)

	// Build k1 (active), k2 (revoked), k3 (retired), k4 (staged).
	for _, step := range []func(){
		func() {
			totpC, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
			if res := h.do(http.MethodPost, "/v1/authority-keys/prepare", map[string]any{"password": h.ownerPass, "totp_code": totpC}, ownerCookie); res.Code != http.StatusCreated {
				t.Fatalf("prepare k2 = %d", res.Code)
			}
		},
		func() {
			h.advance(30 * time.Second)
			totpC, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
			if res := h.do(http.MethodPost, "/v1/authority-keys/k2/revoke", map[string]any{"password": h.ownerPass, "totp_code": totpC}, ownerCookie); res.Code != http.StatusOK {
				t.Fatalf("revoke k2 = %d", res.Code)
			}
		},
		func() {
			h.advance(30 * time.Second)
			totpC, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
			if res := h.do(http.MethodPost, "/v1/authority-keys/prepare", map[string]any{"password": h.ownerPass, "totp_code": totpC}, ownerCookie); res.Code != http.StatusCreated {
				t.Fatalf("prepare k3 = %d", res.Code)
			}
		},
		func() {
			h.advance(30 * time.Second)
			totpC, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
			if res := h.do(http.MethodPost, "/v1/authority-keys/k3/retire", map[string]any{"password": h.ownerPass, "totp_code": totpC}, ownerCookie); res.Code != http.StatusOK {
				t.Fatalf("retire k3 = %d", res.Code)
			}
		},
		func() {
			h.advance(30 * time.Second)
			totpC, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
			if res := h.do(http.MethodPost, "/v1/authority-keys/prepare", map[string]any{"password": h.ownerPass, "totp_code": totpC, "min_mdm_version": "0.4.0"}, ownerCookie); res.Code != http.StatusCreated {
				t.Fatalf("prepare k4 = %d", res.Code)
			}
		},
	} {
		step()
	}

	// Reload to ensure staged/revoked have nil priv before exporting recovery pack.
	reloaded, err := LoadOrInitAuthority(ctx, st, h.box, h.now)
	if err != nil {
		t.Fatal(err)
	}
	pass := "recovery-state-passphrase-2026"
	packBytes, err := reloaded.ExportRecoveryPack(pass, "https://license.vendor.example", h.now)
	if err != nil {
		t.Fatalf("ExportRecoveryPack: %v", err)
	}
	opened, err := OpenRecoveryPack(packBytes, pass)
	if err != nil {
		t.Fatalf("OpenRecoveryPack: %v", err)
	}
	byID := map[string]RecoveryKeyEntry{}
	for _, k := range opened.Keys {
		byID[k.KeyID] = k
	}
	if byID["k1"].State != KeyStateActive || byID["k2"].State != KeyStateRevoked || byID["k3"].State != KeyStateRetired || byID["k4"].State != KeyStateStaged || byID["k4"].MinMDMVersion != "0.4.0" {
		t.Fatalf("recovery pack states mismatch: %+v", byID)
	}

	// Import into a brand-new store & new master key; verify revoked stays revoked and excluded from KeyRing.
	boxNew := testBox(t)
	newStore := NewMemStore()
	recAuth, err := NewAuthorityForRecovery(newStore, boxNew)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recAuth.ImportRecoveryPackWithOptions(ctx, packBytes, pass, RecoveryOptions{ResetUnreadableSecrets: true}, h.now); err != nil {
		t.Fatalf("ImportRecoveryPackWithOptions: %v", err)
	}
	loadedNew, err := LoadOrInitAuthority(ctx, newStore, boxNew, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if k2, ok := loadedNew.GetKey("k2"); !ok || k2.State != KeyStateRevoked || k2.Active {
		t.Fatalf("restored k2 = %+v, want revoked", k2)
	}
	if _, ok := loadedNew.KeyRing().Lookup("k2"); ok {
		t.Fatal("restored KeyRing must exclude revoked k2")
	}
	if _, _, _, err := loadedNew.ActivateKey(ctx, "k2", h.now); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("activating restored revoked k2 err = %v, want ErrKeyRevoked", err)
	}

	// N-1 recovery pack without State field falls back cleanly to active ? "active" : "retired".
	n1Payload := opened
	n1Payload.Keys = append([]RecoveryKeyEntry(nil), opened.Keys...)
	for i := range n1Payload.Keys {
		n1Payload.Keys[i].State = ""
	}
	n1Pack, err := SealRecoveryPack(n1Payload, pass)
	if err != nil {
		t.Fatal(err)
	}
	n1Opened, err := OpenRecoveryPack(n1Pack, pass)
	if err != nil {
		t.Fatalf("OpenRecoveryPack N-1 fallback: %v", err)
	}
	for _, k := range n1Opened.Keys {
		want := KeyStateRetired
		if k.Active {
			want = KeyStateActive
		}
		if k.State != want {
			t.Fatalf("N-1 fallback key %s state = %q, want %q", k.KeyID, k.State, want)
		}
	}

	// Ensure unused rand/sha256/hex imports aren't needed if not referenced directly.
	_ = sha256.Size
	_ = hex.ErrLength
	_ = rand.Reader
}

func TestRotateStepUpAndReadinessGate(t *testing.T) {
	runRotateStepUpAndReadinessParity(t, NewMemStore())
}

func runRotateStepUpAndReadinessParity(t *testing.T, st Store) {
	t.Helper()
	h := newTestHarnessWithStore(t, st)
	ctx := context.Background()
	ownerOp, err := st.GetOperatorByEmail(ctx, h.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	h.advance(30 * time.Second)

	var cust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Rotate Gate Fleet"}, ownerCookie).Body.Bytes(), &cust)

	// Seed 3 active installations: 1 online trusting only k1 (not_trusted for k2), 1 N-1, 1 offline.
	k1OnlyID, _ := seedA5Installation(t, st, h.authority, cust.ID, ownerOp.ID, h.ownerEmail, "K1OnlyMDM", "0.3.0", "annual", nil, h.now)
	_, _ = st.RecordCheckInWithTrustCaps(ctx, CheckInPayload{
		InstanceID: k1OnlyID.ID, KeyFingerprint: k1OnlyID.Fingerprint, ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339),
	}, "10.0.2.1", &VerifiedTrustCaps{TrustedKeyIDs: []string{"k1"}, TrustSource: "embedded"}, h.now)

	n1ID, _ := seedA5Installation(t, st, h.authority, cust.ID, ownerOp.ID, h.ownerEmail, "RotateN1MDM", "0.2.0", "annual", nil, h.now)
	_, _ = st.RecordCheckInWithTrustCaps(ctx, CheckInPayload{
		InstanceID: n1ID.ID, KeyFingerprint: n1ID.Fingerprint, ServerVersion: "0.2.0", Timestamp: h.now.Format(time.RFC3339),
	}, "10.0.2.2", nil, h.now)

	_, _ = seedA5Installation(t, st, h.authority, cust.ID, ownerOp.ID, h.ownerEmail, "RotateAirgapMDM", "0.3.0", "perpetual", nil, h.now)

	// 1. Missing step-up, wrong password, and wrong TOTP are rejected 401 with secret-free denial audits.
	type stepUpBody struct {
		Password string `json:"password,omitempty"`
		TOTPCode string `json:"totp_code,omitempty"`
	}
	v := h.ownerPass + "-mismatch-" + newUUIDString()
	z := "000000"
	totpNow, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	for _, tc := range []struct {
		name string
		body any
	}{
		{"empty_body", map[string]any{}},
		{"wrong_password", stepUpBody{Password: v, TOTPCode: totpNow}},
		{"wrong_totp", stepUpBody{Password: h.ownerPass, TOTPCode: z}},
	} {
		res := h.do(http.MethodPost, "/v1/authority-keys/rotate", tc.body, ownerCookie)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("%s rotate without valid step-up = %d %s, want 401", tc.name, res.Code, res.Body.String())
		}
	}
	if h.authority.ActiveKeyID() != "k1" || len(h.authority.PublicKeys()) != 1 {
		t.Fatalf("failed step-up must not mutate keys: active=%s count=%d", h.authority.ActiveKeyID(), len(h.authority.PublicKeys()))
	}

	// Verify denial audit entries exist and never leak passwords, TOTP codes/secrets, or tokens.
	denyAudits, err := st.ListAudit(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	var denyCount int
	for _, a := range denyAudits {
		if a.Action == "authority_key.rotate_denied" {
			denyCount++
			raw := string(a.Details)
			for _, secret := range []string{h.ownerPass, v, h.ownerTOTP, totpNow, z} {
				if strings.Contains(raw, secret) {
					t.Fatalf("rotate_denied audit leaked secret %q: %s", secret, raw)
				}
			}
			var det map[string]any
			if err := json.Unmarshal(a.Details, &det); err != nil {
				t.Fatalf("rotate_denied details not JSON: %v", err)
			}
			if det["reason"] != "invalid_password" && det["reason"] != "invalid_totp" {
				t.Fatalf("unexpected rotate_denied reason: %v", det)
			}
		}
	}
	if denyCount != 3 {
		t.Fatalf("rotate_denied audit count = %d, want 3", denyCount)
	}

	// 2. Valid step-up without force is blocked 409 fleet_not_ready with all blocker buckets.
	h.advance(30 * time.Second)
	totpGate, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	blockRes := h.do(http.MethodPost, "/v1/authority-keys/rotate", map[string]any{
		"password":  h.ownerPass,
		"totp_code": totpGate,
	}, ownerCookie)
	if blockRes.Code != http.StatusConflict {
		t.Fatalf("rotate without force = %d %s, want 409", blockRes.Code, blockRes.Body.String())
	}
	var blockBody struct {
		Status    string                  `json:"status"`
		Counts    ReadinessCounts         `json:"counts"`
		Blockers  []ReadinessInstallation `json:"blockers"`
		Readiness *AuthorityKeyReadiness  `json:"readiness"`
	}
	if err := json.Unmarshal(blockRes.Body.Bytes(), &blockBody); err != nil {
		t.Fatalf("decode 409 rotate body: %v", err)
	}
	if blockBody.Status != "fleet_not_ready" || blockBody.Counts.TotalEvaluated != 3 ||
		blockBody.Counts.NotTrusted != 1 || blockBody.Counts.NMinus1OrStale != 1 || blockBody.Counts.OfflineUnverified != 1 ||
		len(blockBody.Blockers) != 3 || blockBody.Readiness == nil {
		t.Fatalf("unexpected 409 rotate readiness payload: %+v", blockBody)
	}
	if h.authority.ActiveKeyID() != "k1" || len(h.authority.PublicKeys()) != 1 {
		t.Fatalf("blocked rotate mutated keys: active=%s count=%d", h.authority.ActiveKeyID(), len(h.authority.PublicKeys()))
	}

	// 3. Replaying the same TOTP step is rejected 401.
	replayRes := h.do(http.MethodPost, "/v1/authority-keys/rotate", map[string]any{
		"password":     h.ownerPass,
		"totp_code":    totpGate,
		"force":        true,
		"force_reason": "Should not replay TOTP",
	}, ownerCookie)
	if replayRes.Code != http.StatusUnauthorized {
		t.Fatalf("replayed TOTP on rotate = %d %s, want 401", replayRes.Code, replayRes.Body.String())
	}

	// 4. force=true with empty force_reason is rejected 400.
	h.advance(30 * time.Second)
	totpEmptyReason, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	emptyReasonRes := h.do(http.MethodPost, "/v1/authority-keys/rotate", map[string]any{
		"password":     h.ownerPass,
		"totp_code":    totpEmptyReason,
		"force":        true,
		"force_reason": "   ",
	}, ownerCookie)
	if emptyReasonRes.Code != http.StatusBadRequest {
		t.Fatalf("rotate force without reason = %d %s, want 400", emptyReasonRes.Code, emptyReasonRes.Body.String())
	}

	// 5. force=true with valid force_reason succeeds 201 and writes detailed secret-free audit.
	h.advance(30 * time.Second)
	totpForce, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	forceReason := "Emergency rotate after out-of-band key distribution"
	forceRes := h.do(http.MethodPost, "/v1/authority-keys/rotate", map[string]any{
		"password":     h.ownerPass,
		"totp_code":    totpForce,
		"force":        true,
		"force_reason": forceReason,
	}, ownerCookie)
	if forceRes.Code != http.StatusCreated {
		t.Fatalf("forced rotate = %d %s, want 201", forceRes.Code, forceRes.Body.String())
	}
	if h.authority.ActiveKeyID() != "k2" {
		t.Fatalf("ActiveKeyID after forced rotate = %s, want k2", h.authority.ActiveKeyID())
	}
	if h.authority.keys["k1"].priv != nil {
		t.Fatal("retired key k1 retained plaintext private key in memory after RotateKey")
	}

	audits, err := st.ListAudit(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	var foundRotate bool
	for _, a := range audits {
		if a.Action == "authority_key.rotate" && a.TargetID == "k2" {
			foundRotate = true
			raw := string(a.Details)
			for _, secret := range []string{h.ownerPass, h.ownerTOTP, totpForce} {
				if strings.Contains(raw, secret) {
					t.Fatalf("authority_key.rotate audit leaked secret %q: %s", secret, raw)
				}
			}
			var det struct {
				KeyID       string          `json:"key_id"`
				PrevActive  string          `json:"previous_active_key_id"`
				Forced      bool            `json:"forced"`
				ForceReason string          `json:"force_reason"`
				Readiness   ReadinessCounts `json:"readiness_counts"`
			}
			if err := json.Unmarshal(a.Details, &det); err != nil {
				t.Fatalf("rotate audit details not JSON: %v", err)
			}
			if det.KeyID != "k2" || det.PrevActive != "k1" || !det.Forced || det.ForceReason != forceReason ||
				det.Readiness.NotTrusted != 1 || det.Readiness.NMinus1OrStale != 1 || det.Readiness.OfflineUnverified != 1 {
				t.Fatalf("rotate audit details mismatch: %+v (%s)", det, raw)
			}
		}
	}
	if !foundRotate {
		t.Fatal("missing authority_key.rotate audit entry")
	}
}

func TestRetiredKeysClearPlaintextPrivAndStillUnseal(t *testing.T) {
	runRetiredKeysClearPrivParity(t, NewMemStore())
}

func runRetiredKeysClearPrivParity(t *testing.T, st Store) {
	t.Helper()
	h := newTestHarnessWithStore(t, st)
	ctx := context.Background()

	// Path 1: RotateKey retires k1 and clears k1.priv.
	k2, err := h.authority.RotateKey(ctx, h.now.Add(time.Minute))
	if err != nil {
		t.Fatalf("RotateKey: %v", err)
	}
	if k2.KeyID != "k2" || h.authority.ActiveKeyID() != "k2" {
		t.Fatalf("RotateKey active = %s, want k2", h.authority.ActiveKeyID())
	}
	if h.authority.keys["k1"].info.State != KeyStateRetired || h.authority.keys["k1"].priv != nil {
		t.Fatalf("k1 after RotateKey: state=%s privNil=%v", h.authority.keys["k1"].info.State, h.authority.keys["k1"].priv == nil)
	}

	// Path 2: PrepareKey + ActivateKey retires k2 and clears k2.priv.
	if _, err := h.authority.PrepareKey(ctx, "", h.now.Add(2*time.Minute)); err != nil {
		t.Fatalf("PrepareKey k3: %v", err)
	}
	if _, _, _, err := h.authority.ActivateKey(ctx, "k3", h.now.Add(3*time.Minute)); err != nil {
		t.Fatalf("ActivateKey k3: %v", err)
	}
	if h.authority.keys["k2"].info.State != KeyStateRetired || h.authority.keys["k2"].priv != nil {
		t.Fatalf("k2 after ActivateKey(k3): state=%s privNil=%v", h.authority.keys["k2"].info.State, h.authority.keys["k2"].priv == nil)
	}

	// Path 3: loadAll (via LoadOrInitAuthority) keeps retired k1/k2 priv nil and active k3 non-nil.
	reloaded, err := LoadOrInitAuthority(ctx, st, h.box, h.now.Add(4*time.Minute))
	if err != nil {
		t.Fatalf("LoadOrInitAuthority: %v", err)
	}
	for _, retiredID := range []string{"k1", "k2"} {
		lk, ok := reloaded.keys[retiredID]
		if !ok || lk.info.State != KeyStateRetired || lk.priv != nil {
			t.Fatalf("reloaded retired key %s retained priv or wrong state: ok=%v state=%s privNil=%v", retiredID, ok, lk.info.State, lk.priv == nil)
		}
	}
	if reloaded.keys["k3"].priv == nil {
		t.Fatal("reloaded active key k3 missing priv")
	}

	// Unseal path A: ExportRecoveryPack unseals retired k1 and k2 from PrivateKeySealed.
	pass := newUUIDString()
	packBytes, err := reloaded.ExportRecoveryPack(pass, "https://license.vendor.example", h.now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("ExportRecoveryPack with retired keys: %v", err)
	}
	opened, err := OpenRecoveryPack(packBytes, pass)
	if err != nil {
		t.Fatalf("OpenRecoveryPack: %v", err)
	}
	if len(opened.Keys) != 3 {
		t.Fatalf("recovery pack keys = %d, want 3", len(opened.Keys))
	}
	for _, rk := range opened.Keys {
		seed, err := base64.StdEncoding.DecodeString(rk.PrivateSeedB64)
		if err != nil || len(seed) != ed25519.SeedSize {
			t.Fatalf("recovered key %s invalid seed: len=%d err=%v", rk.KeyID, len(seed), err)
		}
		priv := ed25519.NewKeyFromSeed(seed)
		if base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)) != rk.PublicKey {
			t.Fatalf("recovered key %s public/private mismatch", rk.KeyID)
		}
	}

	// Unseal path B: ActivateKey rollback to retired k1 unseals k1, retires k3, and signs under k1.
	if _, _, _, err := reloaded.ActivateKey(ctx, "k1", h.now.Add(6*time.Minute)); err != nil {
		t.Fatalf("rollback ActivateKey(k1): %v", err)
	}
	if reloaded.keys["k1"].priv == nil || reloaded.keys["k3"].priv != nil {
		t.Fatalf("after rollback to k1: k1.privNil=%v k3.privNil=%v", reloaded.keys["k1"].priv == nil, reloaded.keys["k3"].priv == nil)
	}
	instID := newUUIDString()
	fp := strings.Repeat("b", 64)
	_, rawLic, kid, err := reloaded.SignLicenseV2(instID, fp, 10, "enterprise", "annual", 12, 0, h.now.Add(6*time.Minute))
	if err != nil || kid != "k1" {
		t.Fatalf("SignLicenseV2 after retired k1 rollback: kid=%s err=%v", kid, err)
	}
	if _, err := license.VerifyForInstallation(rawLic, reloaded.KeyRing(), instID, fp); err != nil {
		t.Fatalf("VerifyForInstallation after retired k1 rollback: %v", err)
	}
}
