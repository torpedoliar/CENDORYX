package licenseserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
)

var registrationCodeShape = regexp.MustCompile(`^CDX-REG-[23456789ABCDEFGHJKMNPQRSTUVWXYZ]{5}-[23456789ABCDEFGHJKMNPQRSTUVWXYZ]{5}$`)

// registerInstallation signs a RegistrationPayload with the installation private key.
func registerInstallation(t *testing.T, p RegistrationPayload, priv ed25519.PrivateKey) RegistrationRequest {
	t.Helper()
	req, err := SignRegistrationRequest(p, priv)
	if err != nil {
		t.Fatalf("SignRegistrationRequest: %v", err)
	}
	return req
}

func decodeRegistrationResponse(t *testing.T, body []byte) RegistrationResponse {
	t.Helper()
	var resp RegistrationResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode registration response: %v (%s)", err, body)
	}
	return resp
}

func TestRegistrationHTTPFlow(t *testing.T) {
	h := newTestHarness(t)
	st := h.store
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)

	// Public authority info: fingerprint + active key id, never private material.
	recInfo := h.do(http.MethodGet, "/v1/authority/info", nil, nil)
	if recInfo.Code != http.StatusOK {
		t.Fatalf("GET /v1/authority/info = %d %s", recInfo.Code, recInfo.Body.String())
	}
	var info AuthorityTrustInfo
	if err := json.Unmarshal(recInfo.Body.Bytes(), &info); err != nil {
		t.Fatalf("decode authority info: %v", err)
	}
	if len(info.AuthorityFingerprint) != 64 || info.AuthorityFingerprint != h.authority.AuthorityFingerprint() {
		t.Fatalf("authority fingerprint = %q, want %q", info.AuthorityFingerprint, h.authority.AuthorityFingerprint())
	}
	if info.ActiveKeyID != h.authority.ActiveKeyID() || len(info.Keys) == 0 {
		t.Fatalf("authority info missing active key: %+v", info)
	}
	if strings.Contains(recInfo.Body.String(), "private") || strings.Contains(recInfo.Body.String(), "sealed") {
		t.Fatalf("authority info leaked private material: %s", recInfo.Body.String())
	}

	// GET /v1/authority-keys now exposes the same fingerprint.
	recKeys := h.do(http.MethodGet, "/v1/authority-keys", nil, viewer)
	if recKeys.Code != http.StatusOK {
		t.Fatalf("GET /v1/authority-keys = %d %s", recKeys.Code, recKeys.Body.String())
	}
	var keysOut struct {
		AuthorityFingerprint string `json:"authority_fingerprint"`
	}
	if err := json.Unmarshal(recKeys.Body.Bytes(), &keysOut); err != nil {
		t.Fatalf("decode authority-keys: %v", err)
	}
	if keysOut.AuthorityFingerprint != info.AuthorityFingerprint {
		t.Fatalf("authority-keys fingerprint = %q, want %q", keysOut.AuthorityFingerprint, info.AuthorityFingerprint)
	}

	// Customers and a registration code issued by the operator.
	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Reg HTTP A"}, op)
	if recCust.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", recCust.Code, recCust.Body.String())
	}
	var cust Customer
	if err := json.Unmarshal(recCust.Body.Bytes(), &cust); err != nil {
		t.Fatal(err)
	}

	// valid_minutes validation: below 5 and above 1440 are rejected.
	for _, bad := range []int{4, 1441, -1} {
		rec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{
			"customer_id": cust.ID, "valid_minutes": bad,
		}, op)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("valid_minutes=%d = %d %s, want 400", bad, rec.Code, rec.Body.String())
		}
	}
	// Viewer cannot mint codes.
	if rec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{
		"customer_id": cust.ID,
	}, viewer); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create code = %d %s, want 403", rec.Code, rec.Body.String())
	}
	// GET is viewer-visible; creation is not.
	if rec := h.do(http.MethodGet, "/v1/registration-codes", nil, viewer); rec.Code != http.StatusOK {
		t.Fatalf("viewer list codes = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/v1/registration-codes", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous list codes = %d %s, want 401", rec.Code, rec.Body.String())
	}

	// Default lifetime is 30 minutes and the raw code is shown exactly once.
	recCode := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{
		"customer_id": cust.ID, "label": "Factory 1",
	}, op)
	if recCode.Code != http.StatusCreated {
		t.Fatalf("create registration code = %d %s", recCode.Code, recCode.Body.String())
	}
	var codeOut struct {
		Code             string           `json:"code"`
		RegistrationCode RegistrationCode `json:"registration_code"`
	}
	if err := json.Unmarshal(recCode.Body.Bytes(), &codeOut); err != nil {
		t.Fatalf("decode code create: %v", err)
	}
	if !registrationCodeShape.MatchString(codeOut.Code) {
		t.Fatalf("generated code %q does not match CDX-REG-XXXXX-XXXXX", codeOut.Code)
	}
	if got := codeOut.RegistrationCode.ExpiresAt.Sub(h.now); got != 30*time.Minute {
		t.Fatalf("default expiry = %v, want 30m", got)
	}
	// 10 bytes of the alphabet ≈ 49.4 bits: high-strength one-time code.
	if !strings.HasPrefix(codeOut.Code, "CDX-REG-") || len(codeOut.Code) != len("CDX-REG-XXXXX-XXXXX") {
		t.Fatalf("unexpected code layout: %q", codeOut.Code)
	}

	// Listing never returns plaintext code material.
	recList := h.do(http.MethodGet, "/v1/registration-codes", nil, op)
	if recList.Code != http.StatusOK {
		t.Fatalf("list codes = %d %s", recList.Code, recList.Body.String())
	}
	if strings.Contains(recList.Body.String(), codeOut.Code) || strings.Contains(recList.Body.String(), sha256HexString(codeOut.Code)) {
		t.Fatalf("list leaked raw or hashed code material: %s", recList.Body.String())
	}
	var listOut struct {
		RegistrationCodes []RegistrationCode `json:"registration_codes"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listOut); err != nil {
		t.Fatal(err)
	}
	if len(listOut.RegistrationCodes) != 1 || listOut.RegistrationCodes[0].ID != codeOut.RegistrationCode.ID {
		t.Fatalf("unexpected list: %+v", listOut.RegistrationCodes)
	}
	if listOut.RegistrationCodes[0].CodePrefix != "CDX-REG-"+codeOut.RegistrationCode.ID[:8] {
		t.Fatalf("code prefix = %q, want record-id label %q", listOut.RegistrationCodes[0].CodePrefix, "CDX-REG-"+codeOut.RegistrationCode.ID[:8])
	}
	assertNoCodeCharactersInMetadata(t, recList.Body.Bytes(), codeOut.Code, codeOut.RegistrationCode.ID)

	// Audit metadata must name the record ID, not code characters either.
	auditEntries, err := st.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	for _, entry := range auditEntries {
		if entry.Action != "registration_code.create" {
			continue
		}
		assertNoCodeCharactersInMetadata(t, entry.Details, codeOut.Code, codeOut.RegistrationCode.ID)
	}

	// Registration without an operator session; the response is signed by the authority.
	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	payload := RegistrationPayload{
		RegistrationCode: codeOut.Code,
		InstanceID:       instID,
		PublicKey:        base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint:   fp,
		Name:             "MDM Cikarang",
		Platform:         "linux",
		ServerVersion:    "0.2.7",
		Timestamp:        h.now.Format(time.RFC3339),
	}
	regReq := registerInstallation(t, payload, priv)
	recReg := h.do(http.MethodPost, "/v1/installations/register", regReq, nil)
	if recReg.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", recReg.Code, recReg.Body.String())
	}
	resp := decodeRegistrationResponse(t, recReg.Body.Bytes())
	if err := resp.Verify(regReq, h.authority.KeyRing()); err != nil {
		t.Fatalf("registration response does not verify against authority ring: %v", err)
	}
	if resp.KeyID != h.authority.ActiveKeyID() || resp.AuthorityFingerprint != info.AuthorityFingerprint {
		t.Fatalf("response trust metadata = key %q fp %q", resp.KeyID, resp.AuthorityFingerprint)
	}
	if resp.Installation.ID != instID || resp.Installation.CustomerID != cust.ID {
		t.Fatalf("response installation = %+v", resp.Installation)
	}

	// Replay of the same one-time code fails with 409 code_used; response was consumed.
	if rec := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "code_used") {
		t.Fatalf("code replay = %d %s, want 409 code_used", rec.Code, rec.Body.String())
	}

	// Re-registration with the same instance_id + key uses the same record.
	recCode2 := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op)
	var code2 struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(recCode2.Body.Bytes(), &code2)
	resp2, err := st.ListInstallations(ctx, h.now)
	if err != nil || len(resp2) != 1 {
		t.Fatalf("ListInstallations = %d, %v, want 1", len(resp2), err)
	}
	payload.RegistrationCode = code2.Code
	payload.ServerVersion = "0.2.8"
	regReq2 := registerInstallation(t, payload, priv)
	recReg2 := h.do(http.MethodPost, "/v1/installations/register", regReq2, nil)
	if recReg2.Code != http.StatusCreated {
		t.Fatalf("re-register = %d %s", recReg2.Code, recReg2.Body.String())
	}
	respRe := decodeRegistrationResponse(t, recReg2.Body.Bytes())
	if respRe.Installation.ID != instID || respRe.Installation.ServerVersion != "0.2.8" {
		t.Fatalf("re-registration changed record: %+v", respRe.Installation)
	}
	if insts, err := st.ListInstallations(ctx, h.now); err != nil || len(insts) != 1 {
		t.Fatalf("ListInstallations after re-register = %d, %v, want 1", len(insts), err)
	}

	// Cross-customer registration with the same identity is rejected, code stays unused.
	recCustB := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Reg HTTP B"}, op)
	var custB Customer
	_ = json.Unmarshal(recCustB.Body.Bytes(), &custB)
	recCodeB := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": custB.ID}, op)
	var codeB struct {
		Code             string           `json:"code"`
		RegistrationCode RegistrationCode `json:"registration_code"`
	}
	_ = json.Unmarshal(recCodeB.Body.Bytes(), &codeB)
	payload.RegistrationCode = codeB.Code
	regReqB := registerInstallation(t, payload, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/register", regReqB, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "customer_mismatch") {
		t.Fatalf("cross-customer register = %d %s, want 409 customer_mismatch", rec.Code, rec.Body.String())
	}
	assertCodeUnused(t, st, codeB.RegistrationCode.ID)

	// Changed key material for an existing identity is rejected, code stays unused.
	recCodeK := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op)
	var codeK struct {
		Code             string           `json:"code"`
		RegistrationCode RegistrationCode `json:"registration_code"`
	}
	_ = json.Unmarshal(recCodeK.Body.Bytes(), &codeK)
	pubOther, privOther, fpOther := newInstKeys(t)
	payload.RegistrationCode = codeK.Code
	payload.PublicKey = base64.StdEncoding.EncodeToString(pubOther)
	payload.KeyFingerprint = fpOther
	regReqK := registerInstallation(t, payload, privOther)
	if rec := h.do(http.MethodPost, "/v1/installations/register", regReqK, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "key_mismatch") {
		t.Fatalf("changed-key register = %d %s, want 409 key_mismatch", rec.Code, rec.Body.String())
	}
	assertCodeUnused(t, st, codeK.RegistrationCode.ID)

	// Expired and revoked codes map to 410 with distinct statuses.
	recExp := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID, "valid_minutes": 5}, op)
	var codeExp struct {
		Code             string           `json:"code"`
		RegistrationCode RegistrationCode `json:"registration_code"`
	}
	_ = json.Unmarshal(recExp.Body.Bytes(), &codeExp)
	h.advance(6 * time.Minute)
	freshPub, freshPriv, freshFP := newInstKeys(t)
	expPayload := RegistrationPayload{
		RegistrationCode: codeExp.Code, InstanceID: newUUIDString(),
		PublicKey: base64.StdEncoding.EncodeToString(freshPub), KeyFingerprint: freshFP,
		Timestamp: h.now.Format(time.RFC3339),
	}
	if rec := h.do(http.MethodPost, "/v1/installations/register", registerInstallation(t, expPayload, freshPriv), nil); rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "code_expired") {
		t.Fatalf("expired code register = %d %s, want 410 code_expired", rec.Code, rec.Body.String())
	}

	recRev := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op)
	var codeRev struct {
		Code             string           `json:"code"`
		RegistrationCode RegistrationCode `json:"registration_code"`
	}
	_ = json.Unmarshal(recRev.Body.Bytes(), &codeRev)
	if rec := h.do(http.MethodPost, "/v1/registration-codes/"+codeRev.RegistrationCode.ID+"/revoke", nil, op); rec.Code != http.StatusOK {
		t.Fatalf("revoke code = %d %s", rec.Code, rec.Body.String())
	}
	revPayload := RegistrationPayload{
		RegistrationCode: codeRev.Code, InstanceID: newUUIDString(),
		PublicKey: base64.StdEncoding.EncodeToString(freshPub), KeyFingerprint: freshFP,
		Timestamp: h.now.Format(time.RFC3339),
	}
	if rec := h.do(http.MethodPost, "/v1/installations/register", registerInstallation(t, revPayload, freshPriv), nil); rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "code_revoked") {
		t.Fatalf("revoked code register = %d %s, want 410 code_revoked", rec.Code, rec.Body.String())
	}
}

// assertNoCodeCharactersInMetadata fails if a listing body or audit entry carries any fragment
// of the one-time code (or its hash). Metadata may only name the public record ID.
func assertNoCodeCharactersInMetadata(t *testing.T, body []byte, rawCode, recordID string) {
	t.Helper()
	for _, fragment := range []string{rawCode, rawCode[8:], rawCode[8:13], rawCode[14:], sha256HexString(rawCode)} {
		if fragment == "" || fragment == recordID {
			continue
		}
		if bytes.Contains(body, []byte(fragment)) {
			t.Fatalf("metadata leaked code fragment %q: %s", fragment, body)
		}
	}
}

// assertCodeUnused fails when a rejected registration consumed the code.
func assertCodeUnused(t *testing.T, st Store, codeID string) {
	t.Helper()
	codes, err := st.ListRegistrationCodes(context.Background())
	if err != nil {
		t.Fatalf("ListRegistrationCodes: %v", err)
	}
	for _, rc := range codes {
		if rc.ID == codeID {
			if rc.UsedAt != nil {
				t.Fatalf("code %s was consumed although the registration was rejected", rc.ID)
			}
			return
		}
	}
	t.Fatalf("code %s not found", codeID)
}

func TestRegistrationBadSignaturesAndIdentity(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Sig Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(recCust.Body.Bytes(), &cust)

	issueCode := func() string {
		rec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op)
		var out struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Code
	}

	pub, priv, fp := newInstKeys(t)
	_, roguePriv, _ := newInstKeys(t)
	raw := issueCode()
	payload := RegistrationPayload{
		RegistrationCode: raw, InstanceID: newUUIDString(),
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Timestamp: h.now.Format(time.RFC3339),
	}

	// Signature from a foreign key.
	foreign := registerInstallation(t, payload, roguePriv)
	if rec := h.do(http.MethodPost, "/v1/installations/register", foreign, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("foreign signature = %d %s, want 401", rec.Code, rec.Body.String())
	}

	// Stale timestamp outside the check-in skew.
	stale := payload
	stale.Timestamp = h.now.Add(-time.Hour).Format(time.RFC3339)
	if rec := h.do(http.MethodPost, "/v1/installations/register", registerInstallation(t, stale, priv), nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("stale timestamp = %d %s, want 401", rec.Code, rec.Body.String())
	}

	// Public key and fingerprint that disagree.
	mismatch := payload
	mismatch.KeyFingerprint = strings.Repeat("a", 64)
	if rec := h.do(http.MethodPost, "/v1/installations/register", registerInstallation(t, mismatch, priv), nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("fingerprint mismatch = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Unknown code.
	unknown := payload
	unknown.RegistrationCode = "CDX-REG-UNKWN-UNKWN"
	if rec := h.do(http.MethodPost, "/v1/installations/register", registerInstallation(t, unknown, priv), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown code = %d %s, want 404", rec.Code, rec.Body.String())
	}

	// Rejected attempts did not consume the code; the legitimate request still works.
	rec := h.do(http.MethodPost, "/v1/installations/register", registerInstallation(t, payload, priv), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("legitimate register after rejected attempts = %d %s", rec.Code, rec.Body.String())
	}
}

func TestRegistrationRateLimit(t *testing.T) {
	h := newTestHarness(t)
	st := h.store
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Rate Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(recCust.Body.Bytes(), &cust)
	recCode := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op)
	var codeOut struct {
		Code             string           `json:"code"`
		RegistrationCode RegistrationCode `json:"registration_code"`
	}
	_ = json.Unmarshal(recCode.Body.Bytes(), &codeOut)

	_, roguePriv, _ := newInstKeys(t)
	sawLimit := 0
	for i := 0; i < 40; i++ {
		pubBad, _, fpBad := newInstKeys(t)
		req := registerInstallation(t, RegistrationPayload{
			RegistrationCode: codeOut.Code, InstanceID: newUUIDString(),
			PublicKey: base64.StdEncoding.EncodeToString(pubBad), KeyFingerprint: fpBad,
			Timestamp: h.now.Format(time.RFC3339),
		}, roguePriv)
		rec := h.do(http.MethodPost, "/v1/installations/register", req, nil)
		switch rec.Code {
		case http.StatusUnauthorized:
		case http.StatusTooManyRequests:
			sawLimit++
		default:
			t.Fatalf("attempt %d = %d %s", i, rec.Code, rec.Body.String())
		}
	}
	if sawLimit == 0 {
		t.Fatal("registration attempts were never rate-limited")
	}

	// Failed attempts never touch the code, so it stays redeemable by its owner.
	codes, err := st.ListRegistrationCodes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, rc := range codes {
		if rc.ID == codeOut.RegistrationCode.ID && rc.UsedAt != nil {
			t.Fatal("rate-limited attempts consumed the registration code")
		}
	}
}

func TestRegistrationResponseVerifyRejectsTampering(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Tamper Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(recCust.Body.Bytes(), &cust)
	recCode := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op)
	var codeOut struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(recCode.Body.Bytes(), &codeOut)

	pub, priv, fp := newInstKeys(t)
	payload := RegistrationPayload{
		RegistrationCode: codeOut.Code, InstanceID: newUUIDString(),
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Timestamp: h.now.Format(time.RFC3339),
	}
	req := registerInstallation(t, payload, priv)
	rec := h.do(http.MethodPost, "/v1/installations/register", req, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
	}
	resp := decodeRegistrationResponse(t, rec.Body.Bytes())

	// Tamper: a different installation record or fingerprint must break verification.
	tampered := resp
	tampered.Installation.CustomerID = newUUIDString()
	if err := tampered.Verify(req, h.authority.KeyRing()); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered response verify = %v, want ErrInvalidSignature", err)
	}
	// Tamper: fingerprint swap.
	tamperedFP := resp
	tamperedFP.AuthorityFingerprint = strings.Repeat("b", 64)
	if err := tamperedFP.Verify(req, h.authority.KeyRing()); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered fingerprint verify = %v, want ErrInvalidSignature", err)
	}
	// Unknown authority key id.
	tamperedKey := resp
	tamperedKey.KeyID = "k-unknown"
	if err := tamperedKey.Verify(req, h.authority.KeyRing()); !errors.Is(err, license.ErrUnknownKeyID) {
		t.Fatalf("unknown key verify = %v, want ErrUnknownKeyID", err)
	}
	// The response is bound to its request: a different instance payload fails.
	otherPayload := payload
	otherPayload.InstanceID = newUUIDString()
	_, otherPriv, _ := newInstKeys(t)
	otherReq := registerInstallation(t, otherPayload, otherPriv)
	if err := resp.Verify(otherReq, h.authority.KeyRing()); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("rebound response verify = %v, want ErrInvalidSignature", err)
	}
	// Self-consistent fields actually match the persisted record.
	inst, err := h.store.GetInstallation(context.Background(), payload.InstanceID, h.now)
	if err != nil {
		t.Fatalf("GetInstallation: %v", err)
	}
	if inst.KeyFingerprint != identity.Fingerprint(pub) {
		t.Fatalf("stored fingerprint = %q", inst.KeyFingerprint)
	}
}

func TestRegistrationCodeValidationAndAudit(t *testing.T) {
	h := newTestHarness(t)
	st := h.store
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Validation Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(recCust.Body.Bytes(), &cust)
	inactive := false
	recPatch := h.do(http.MethodPatch, "/v1/customers/"+cust.ID, map[string]any{"name": "Validation Cust", "active": inactive}, op)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("deactivate customer = %d %s", recPatch.Code, recPatch.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op); rec.Code != http.StatusConflict {
		t.Fatalf("inactive customer code = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": "not-a-uuid"}, op); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad customer_id = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{}, op); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing customer_id = %d %s, want 400", rec.Code, rec.Body.String())
	}

	recHC := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Audit Cust"}, op)
	var hc Customer
	_ = json.Unmarshal(recHC.Body.Bytes(), &hc)
	recCode := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": hc.ID, "valid_minutes": 15}, op)
	if recCode.Code != http.StatusCreated {
		t.Fatalf("create code = %d %s", recCode.Code, recCode.Body.String())
	}
	var created struct {
		Code             string           `json:"code"`
		RegistrationCode RegistrationCode `json:"registration_code"`
	}
	_ = json.Unmarshal(recCode.Body.Bytes(), &created)

	// Revoke idempotence/conflict semantics.
	if rec := h.do(http.MethodPost, "/v1/registration-codes/"+created.RegistrationCode.ID+"/revoke", nil, op); rec.Code != http.StatusOK {
		t.Fatalf("revoke = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/registration-codes/"+created.RegistrationCode.ID+"/revoke", nil, op); rec.Code != http.StatusConflict {
		t.Fatalf("double revoke = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/registration-codes/not-a-uuid/revoke", nil, op); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad revoke id = %d %s, want 400", rec.Code, rec.Body.String())
	}

	audit, err := st.ListAudit(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range audit {
		seen[e.Action] = true
	}
	for _, action := range []string{"registration_code.create", "registration_code.revoke"} {
		if !seen[action] {
			t.Fatalf("audit action %q missing", action)
		}
	}
}

func TestRegistrationHTTPPositivePathUsesStoreContract(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Shape Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(recCust.Body.Bytes(), &cust)
	recCode := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op)
	var codeOut struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(recCode.Body.Bytes(), &codeOut)

	pub, priv, fp := newInstKeys(t)
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	payload := RegistrationPayload{
		RegistrationCode: codeOut.Code, InstanceID: newUUIDString(),
		PublicKey: pubB64, KeyFingerprint: fp,
		Name: "Shape MDM", Platform: "linux", ServerVersion: "0.2.7",
		Timestamp: h.now.Format(time.RFC3339),
	}
	rec := h.do(http.MethodPost, "/v1/installations/register", registerInstallation(t, payload, priv), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
	}
	resp := decodeRegistrationResponse(t, rec.Body.Bytes())
	if resp.Status != "registered" || resp.Installation.LastRegistrationStatus != "succeeded" {
		t.Fatalf("response status = %q installation = %+v", resp.Status, resp.Installation)
	}
	if !resp.Installation.LastRegistrationAt.Equal(h.now) {
		t.Fatalf("last_registration_at = %v, want %v", resp.Installation.LastRegistrationAt, h.now)
	}
	// The JSON contract pins field names an MDM client will depend on.
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"status", "key_id", "authority_fingerprint", "installation", "signature"} {
		if _, ok := raw[field]; !ok {
			t.Fatalf("response missing field %q: %s", field, rec.Body.String())
		}
	}
	if _, ok := raw["signature"].(string); !ok {
		t.Fatal("signature must be a base64 string")
	}
}

var _ = fmt.Sprintf
