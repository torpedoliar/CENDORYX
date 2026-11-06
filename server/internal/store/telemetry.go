package store

import (
	"context"
	"fmt"
)

// InstallationTelemetry is the coarse report the Central phone-home needs (T11): how many
// devices the whole installation manages and whether any tenant carries an activated
// license. Coarse by design — the owner's monitoring view needs a heartbeat, not a census.
func (p *PG) InstallationTelemetry(ctx context.Context) (devices int, licenseState string, err error) {
	tenants, err := p.ExpiryTenants(ctx)
	if err != nil {
		return 0, "", fmt.Errorf("list tenants for telemetry: %w", err)
	}
	licensed := false
	for _, t := range tenants {
		n, err := p.CountTenantDevices(ctx, t)
		if err == nil {
			devices += n
		}
		if rec, err := p.GetLicense(ctx, t); err == nil && rec != nil {
			licensed = true
		}
	}
	if licensed {
		return devices, "licensed", nil
	}
	return devices, "unlicensed", nil
}
