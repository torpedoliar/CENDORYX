package store

import (
	"context"
	"fmt"
)

// InstallationTelemetry is the coarse report the Central phone-home needs (T11): how many
// devices the whole installation manages and whether the installation carries an activated
// license. Coarse by design — the owner's monitoring view needs a heartbeat, not a census.
func (p *PG) InstallationTelemetry(ctx context.Context) (devices int, licenseState string, err error) {
	devices, err = p.CountInstallationDevices(ctx)
	if err != nil {
		return 0, "", fmt.Errorf("count devices for telemetry: %w", err)
	}
	if rec, err := p.GetInstanceLicense(ctx); err == nil && rec != nil {
		return devices, "licensed", nil
	}
	tenants, err := p.ExpiryTenants(ctx)
	if err != nil {
		return devices, "unlicensed", nil
	}
	for _, t := range tenants {
		if rec, err := p.GetLicense(ctx, t); err == nil && rec != nil {
			return devices, "licensed", nil
		}
	}
	return devices, "unlicensed", nil
}
