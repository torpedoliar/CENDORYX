package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

// Task 13 Central-side rule: an upgrade_official proposal is accepted only for an existing
// official cendoryx release whose manifest verifies, is not yanked, is entitled for this
// installation's license, respects the pinned version, and carries a valid maintenance window.
func TestUpgradeOfficialProposalValidation(t *testing.T) {
	h := newHarnessWithRelease(t)
	st := h.store
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	cust, instID, fp, _ := newRegistrationThroughAPIWithCookie(t, h.testHarness, "Upgrade Cust", op)
	// Entitlement needs an active license bound to this installation, as a real MDM would have.
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 25, "edition": "enterprise", "term": "annual", "months": 12, "maintenance_months": 12,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("issue license = %d %s", rec.Code, rec.Body.String())
	}
	_ = cust
	_ = fp

	valid := h.upgradeRelease
	propose := func(params map[string]any, window any) (int, string) {
		body := map[string]any{"action_type": "upgrade_official", "params": params, "requires_approval": true}
		if window != nil {
			body["window"] = window
		}
		rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", body, op)
		return rec.Code, rec.Body.String()
	}

	// Unknown release id -> 400 with a clear reason (never a silent task).
	code, body := propose(map[string]any{"release_id": newUUIDString()}, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("unknown release = %d %s, want 400", code, body)
	}

	// Release of another product -> refused.
	foreign := h.foreignRelease
	code, body = propose(map[string]any{"release_id": foreign.ID}, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("foreign product release = %d %s, want 400", code, body)
	}

	// Yanked release -> refused.
	if _, err := st.GetRelease(context.Background(), valid.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.YankRelease(context.Background(), valid.ID, "test", "ops@vendor.example", h.now); err != nil {
		t.Fatal(err)
	}
	code, body = propose(map[string]any{"release_id": valid.ID}, nil)
	if code != http.StatusBadRequest || !strings.Contains(body, "yank") {
		t.Fatalf("yanked release = %d %s, want 400 yank", code, body)
	}
	// Restore for the remaining cases.
	if _, err := st.UnyankRelease(context.Background(), valid.ID, "ops@vendor.example"); err != nil {
		t.Fatal(err)
	}

	// Bad maintenance window: only one side set, or end before start.
	for _, w := range []map[string]any{
		{"start": h.now.Format(time.RFC3339)},
		{"start": h.now.Add(time.Hour).Format(time.RFC3339), "end": h.now.Format(time.RFC3339)},
	} {
		code, body = propose(map[string]any{"release_id": valid.ID}, w)
		if code != http.StatusBadRequest {
			t.Fatalf("bad window %v = %d %s, want 400", w, code, body)
		}
	}

	// Valid window and valid release -> task created with the closed params.
	code, body = propose(map[string]any{"release_id": valid.ID}, map[string]any{
		"start": h.now.Add(10 * time.Minute).Format(time.RFC3339),
		"end":   h.now.Add(2 * time.Hour).Format(time.RFC3339),
	})
	if code != http.StatusCreated {
		t.Fatalf("valid upgrade proposal = %d %s, want 201", code, body)
	}
	var task RemoteTask
	if err := json.Unmarshal([]byte(body), &task); err != nil {
		t.Fatal(err)
	}
	if task.ActionType != TaskActionUpgradeOfficial || !task.RequiresApproval {
		t.Fatalf("task = %+v", task)
	}
	var stored struct {
		ReleaseID string `json:"release_id"`
	}
	if err := json.Unmarshal(task.Params, &stored); err != nil || stored.ReleaseID != valid.ID {
		t.Fatalf("stored params = %s (%v)", task.Params, err)
	}
}

// upgradeHarness extends the standard harness with a signed release keyring and two seeded
// releases (an official cendoryx one and a foreign-product one).
type upgradeHarness struct {
	*testHarness
	upgradeRelease ReleaseRecord
	foreignRelease ReleaseRecord
}

func newHarnessWithRelease(t *testing.T) *upgradeHarness {
	t.Helper()
	base := newTestHarness(t)
	relPub, relPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr := license.KeyRing{"r1": relPub}
	base.handler = NewHandler(Options{
		Store:        base.store,
		Authority:    base.authority,
		Box:          base.box,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(100, 300),
		ReleaseKeys:  kr,
		Now: func() time.Time {
			base.mu.Lock()
			defer base.mu.Unlock()
			return base.now
		},
	})
	out := &upgradeHarness{testHarness: base}
	out.upgradeRelease = seedUpgradeRelease(t, base, relPriv, release.ProductCendoryx, "0.2.9")
	out.foreignRelease = seedUpgradeRelease(t, base, relPriv, release.ProductLicenseServer, "0.3.0")
	return out
}

// seedUpgradeRelease stores a manifest-signed release without touching the filesystem: the
// proposal path only verifies the manifest, not the artifacts.
func seedUpgradeRelease(t *testing.T, h *testHarness, relPriv ed25519.PrivateKey, product, version string) ReleaseRecord {
	t.Helper()
	m := release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       product,
		Version:       version,
		Channel:       release.ChannelStable,
		ReleasedAt:    h.now.UTC().Format(time.RFC3339),
		Artifacts: []release.ArtifactSpec{{
			OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
			Filename: product + "-" + version + ".tar.gz", SizeBytes: 16,
			SHA256: strings.Repeat("ab", 32),
		}},
	}
	signed, err := release.SignManifest(m, "r1", relPriv)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(signed)
	rec, err := h.store.CreateRelease(context.Background(), ReleaseRecord{
		Product: product, Version: version, Channel: m.Channel,
		ReleasedAt: h.now, SignerKeyID: "r1", Verified: true,
		Manifest: raw, Artifacts: m.Artifacts, StorageRelDir: product + "/" + version,
	}, "operator", "", "ops@vendor.example", h.now)
	if err != nil {
		t.Fatalf("seed release %s: %v", product, err)
	}
	return rec
}
