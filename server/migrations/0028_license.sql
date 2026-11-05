-- Licensing (ADR 0008): one live license per tenant, issued by the central authority and
-- stored here ONLY after its Ed25519 signature verified against the configured public key.
-- The server never stores an unverified payload. seats is the device seat count; expiry
-- drives the grace -> read-only lifecycle; editions gate feature surfaces (editions.md).
CREATE TABLE license (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL UNIQUE REFERENCES tenant(id) ON DELETE CASCADE,
    instance_id uuid NOT NULL DEFAULT gen_random_uuid(),
    seats integer NOT NULL CHECK (seats BETWEEN 1 AND 1000000),
    edition text NOT NULL CHECK (edition IN ('essential', 'professional', 'enterprise')),
    term text NOT NULL CHECK (term IN ('monthly', 'annual', 'perpetual')),
    issued_at timestamptz NOT NULL,
    expires_at timestamptz,
    maintenance_until timestamptz,
    license_payload jsonb NOT NULL,
    signature text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (term = 'perpetual' OR expires_at IS NOT NULL),
    CHECK (term <> 'perpetual' OR maintenance_until IS NOT NULL)
);

ALTER TABLE license FORCE ROW LEVEL SECURITY;
CREATE POLICY license_tenant_isolation ON license
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- The runtime role reads the license for enforcement and updates nothing: activation is a
-- CLI path under the migrator, so a compromised runtime process cannot forge entitlement.
-- The SELECT grant lives in dev/app-role.sql: this migration runs before the role exists
-- on a fresh database (CI applies migrations, then the role file).

