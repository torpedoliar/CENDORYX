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

// editionGated are the features editionGate refuses: it also locks them when a lapsed
// license falls back to essential.
var editionGated = map[string]bool{"app_catalog": true, "file_push": true, "remote_view": true, "geofence": true, "shift_mode": true}

// editionLacks is editionGate's rule: the effective edition leaves the feature out.
func editionLacks(eff store.EffectiveLicense, feature string) bool {
	edition := eff.EffectiveEdition()
	return edition != "" && !license.HasFeature(edition, feature)
}

// licenseUnreadable answers a paid write while the license cannot be read. Refusing it as
// Essential would tell a Professional customer the wrong thing; letting it through would
// open paid features.
func licenseUnreadable(w http.ResponseWriter, eff store.EffectiveLicense) bool {
	if eff.Status != store.LicenseStatusUnavailable {
		return false
	}
	writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "unavailable", Reason: "status lisensi belum bisa dibaca, coba lagi"})
	return true
}

// lockedUnder reports whether a license that is itself in force excludes the feature.
// Unlicensed and lapsed installations keep their earlier behaviour: only the older
// editionGate callers fall back to essential for those.
func lockedUnder(opts Options, eff store.EffectiveLicense, feature string) bool {
	if !opts.hasLicenseEnforcement() || (eff.Status != store.LicenseStatusValid && eff.Status != store.LicenseStatusGrace) {
		return false
	}
	return !license.HasFeature(eff.EffectiveEdition(), feature)
}

// requireEdition writes the refusal and returns false when the feature is locked. Reads
// stay open while the license cannot be read; writes wait for it.
func requireEdition(opts Options, w http.ResponseWriter, r *http.Request, s store.Session, feature string) bool {
	if !opts.hasLicenseEnforcement() {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	eff := resolveEffectiveLicense(ctx, opts, s.TenantID)
	if r.Method != http.MethodGet && r.Method != http.MethodHead && licenseUnreadable(w, eff) {
		return false
	}
	if !lockedUnder(opts, eff, feature) {
		return true
	}
	writeEditionRefusal(w, eff)
	return false
}

// lapsedReasons say why a license that is not in force leaves a feature out. Naming an
// edition there would tell a Professional customer they bought the wrong one.
var lapsedReasons = map[store.EffectiveLicenseStatus]string{
	store.LicenseStatusExpired:    "Lisensi sudah berakhir. Perpanjang untuk memakai fitur ini.",
	store.LicenseStatusRevoked:    "Lisensi sudah dibatalkan. Hubungi pemasok Cendoryx untuk memakai fitur ini.",
	store.LicenseStatusInvalid:    "Lisensi tidak sah. Pasang ulang lisensi untuk memakai fitur ini.",
	store.LicenseStatusUnlicensed: "Belum ada lisensi aktif. Pasang lisensi untuk memakai fitur ini.",
}

func writeEditionRefusal(w http.ResponseWriter, eff store.EffectiveLicense) {
	reason, lapsed := lapsedReasons[eff.Status]
	if !lapsed {
		reason = "the " + eff.EffectiveEdition() + " edition does not include this feature"
	}
	writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: reason})
}

// keepsPaidParts refuses a policy document that adds or changes a paid part the license
// does not include. What is already published stays savable and removable. A draft save
// may also keep what the current draft holds; publishing may not.
func keepsPaidParts(ctx context.Context, w http.ResponseWriter, opts Options, tenantID, policyID string, next []byte) bool {
	if !opts.hasLicenseEnforcement() {
		return true
	}
	eff := resolveEffectiveLicense(ctx, opts, tenantID)
	if eff.Status != store.LicenseStatusUnavailable && !lockedUnder(opts, eff, "kiosk_multi") {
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
		if !licenseUnreadable(w, eff) {
			writeEditionRefusal(w, eff)
		}
		return false
	}
	return true
}
