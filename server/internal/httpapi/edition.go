package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/policyrules"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// paidFeatures are the license features the server enforces (docs/editions.md).
var paidFeatures = []string{"kiosk_multi", "app_catalog", "web_filter", "shift_mode", "oem_config", "location", "file_push", "export", "windows_agent", "remote_view", "geofence"}

// lockedUnder reports whether a license that is itself in force excludes the feature.
// Unlicensed and lapsed installations keep their earlier behaviour: only the older
// editionGate callers fall back to essential for those.
func lockedUnder(opts Options, eff store.EffectiveLicense, feature string) bool {
	if !opts.hasLicenseEnforcement() || (eff.Status != store.LicenseStatusValid && eff.Status != store.LicenseStatusGrace) {
		return false
	}
	return !license.HasFeature(eff.EffectiveEdition(), feature)
}

// requireEdition writes the edition refusal and returns false when the feature is locked.
func requireEdition(opts Options, w http.ResponseWriter, r *http.Request, s store.Session, feature string) bool {
	if !opts.hasLicenseEnforcement() {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	eff := resolveEffectiveLicense(ctx, opts, s.TenantID)
	if !lockedUnder(opts, eff, feature) {
		return true
	}
	writeEditionRefusal(w, eff.EffectiveEdition())
	return false
}

func writeEditionRefusal(w http.ResponseWriter, edition string) {
	writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "the " + edition + " edition does not include this feature"})
}

// keepsPaidParts refuses a policy document that adds or changes a paid part the license
// does not include. What is already published stays savable and removable. A draft save
// may also keep what the current draft holds; publishing may not.
func keepsPaidParts(ctx context.Context, w http.ResponseWriter, opts Options, tenantID, policyID string, next []byte) bool {
	if !opts.hasLicenseEnforcement() {
		return true
	}
	eff := resolveEffectiveLicense(ctx, opts, tenantID)
	if !lockedUnder(opts, eff, "kiosk_multi") {
		return true
	}
	d, err := opts.Policies.GetPolicy(ctx, tenantID, policyID)
	if err != nil {
		writePolicyError(w, "read policy", err)
		return false
	}
	var existing [][]byte
	var draft []byte
	published := false
	for _, v := range d.Versions { // newest first
		switch {
		case v.State == "draft":
			draft = v.Rules
		case v.State == "published" && !published:
			published = true
			existing = append(existing, v.Rules)
		}
	}
	if next == nil { // publish: the stored draft against what devices already run
		if draft == nil {
			return true
		}
		next = draft
	} else if draft != nil {
		existing = append(existing, draft)
	}
	if feature := policyrules.AddedPaidFeature(next, existing...); feature != "" {
		writeEditionRefusal(w, eff.EffectiveEdition())
		return false
	}
	return true
}
