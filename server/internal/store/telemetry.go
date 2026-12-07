package store

import (
	"context"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// InstallationTelemetry is the coarse report the Central phone-home needs (T11): how many
// devices the whole installation manages and the current evaluated state of its license.
// Coarse by design — the owner's monitoring view needs a heartbeat, not a census.
func (p *PG) InstallationTelemetry(ctx context.Context) (devices int, licenseState string, err error) {
	return p.installationTelemetryAt(ctx, time.Now().UTC())
}

func (p *PG) installationTelemetryAt(ctx context.Context, now time.Time) (devices int, licenseState string, err error) {
	devices, err = p.CountInstallationDevices(ctx)
	if err != nil {
		return 0, "", fmt.Errorf("count devices for telemetry: %w", err)
	}
	if rec, err := p.GetInstanceLicense(ctx); err == nil && rec != nil {
		return devices, telemetryLicenseState(rec, now), nil
	}
	tenants, err := p.ExpiryTenants(ctx)
	if err != nil {
		return devices, "unlicensed", nil
	}
	for _, t := range tenants {
		if rec, err := p.GetLicense(ctx, t); err == nil && rec != nil {
			return devices, telemetryLicenseState(rec, now), nil
		}
	}
	return devices, "unlicensed", nil
}

func telemetryLicenseState(rec *LicenseRecord, now time.Time) string {
	lp := license.Payload{Term: rec.Term, ExpiresAt: rec.ExpiresAt}
	switch lp.Evaluate(now, true) {
	case license.StateGrace:
		return "grace"
	case license.StateExpired:
		return "expired"
	default:
		return "licensed"
	}
}
