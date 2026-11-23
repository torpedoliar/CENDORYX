-- Licensing v2 (ADR 0059, pilot plan Task 11): one singleton license for the whole
-- installation instead of one row per tenant. Seats count all active devices across every
-- tenant; runtime role cendoryx_app keeps read-only access.
CREATE TABLE IF NOT EXISTS instance_license (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    instance_id uuid NOT NULL,
    format_version integer NOT NULL DEFAULT 1 CHECK (format_version IN (1, 2)),
    key_id text NOT NULL DEFAULT '',
    instance_key_fingerprint text NOT NULL DEFAULT '',
    seats integer NOT NULL CHECK (seats BETWEEN 1 AND 1000000),
    edition text NOT NULL CHECK (edition IN ('essential', 'professional', 'enterprise')),
    term text NOT NULL CHECK (term IN ('monthly', 'annual', 'perpetual')),
    issued_at timestamptz NOT NULL,
    expires_at timestamptz,
    maintenance_until timestamptz,
    license_payload jsonb NOT NULL,
    signature text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (term = 'perpetual' OR expires_at IS NOT NULL),
    CHECK (term <> 'perpetual' OR maintenance_until IS NOT NULL)
);

-- Migrate any pre-existing per-tenant license row (newest created_at wins).
INSERT INTO instance_license (
    singleton, instance_id, format_version, key_id, instance_key_fingerprint,
    seats, edition, term, issued_at, expires_at, maintenance_until,
    license_payload, signature, created_at, updated_at
)
SELECT true, instance_id, 1, '', '',
    seats, edition, term, issued_at, expires_at, maintenance_until,
    license_payload, signature, created_at, created_at
FROM license
ORDER BY created_at DESC
LIMIT 1
ON CONFLICT (singleton) DO NOTHING;

-- Installation-wide active device count across all tenants without weakening device RLS.
CREATE OR REPLACE FUNCTION public.cendoryx_installation_device_count() RETURNS integer
LANGUAGE sql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
    SELECT count(*)::integer FROM public.device WHERE retired_at IS NULL;
$$;

REVOKE ALL ON FUNCTION public.cendoryx_installation_device_count() FROM PUBLIC;
