package store

import (
	"context"
	"fmt"
	"time"
)

// InstallationTelemetry is the coarse report the Central phone-home needs (T11): how many
// devices the whole installation manages and the current evaluated state of its license.
// Coarse by design — the owner's monitoring view needs a heartbeat, not a census.
func (p *PG) InstallationTelemetry(ctx context.Context) (devices int, licenseState string, err error) {
	return p.installationTelemetryAt(ctx, p.licenseNow())
}

func (p *PG) installationTelemetryAt(ctx context.Context, now time.Time) (devices int, licenseState string, err error) {
	devices, err = p.CountInstallationDevices(ctx)
	if err != nil {
		return 0, "", fmt.Errorf("count devices for telemetry: %w", err)
	}
	eff := p.resolveEffectiveLicenseWithDB(ctx, p.pool, "", now)
	if eff.Status == LicenseStatusUnlicensed {
		if tenants, tErr := p.ExpiryTenants(ctx); tErr == nil {
			for _, t := range tenants {
				tEff := p.resolveEffectiveLicenseWithDB(ctx, p.pool, t, now)
				if tEff.Status != LicenseStatusUnlicensed && tEff.Status != LicenseStatusNone {
					eff = tEff
					break
				}
			}
		}
	}
	return devices, telemetryStatusString(eff.Status), nil
}

func telemetryStatusString(st EffectiveLicenseStatus) string {
	switch st {
	case LicenseStatusValid:
		return "licensed"
	case LicenseStatusGrace:
		return "grace"
	case LicenseStatusExpired:
		return "expired"
	case LicenseStatusRevoked:
		return "revoked"
	case LicenseStatusInvalid:
		return "invalid"
	case LicenseStatusUnavailable:
		return "unavailable"
	default:
		return "unlicensed"
	}
}
