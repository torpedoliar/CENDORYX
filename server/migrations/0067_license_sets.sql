-- ADR 0066 Fase A: current license set projection on the MDM (v3 license sets).
-- Expand-only: instance_settings['license.signed_file'] stays the authoritative MDM
-- license artifact; license_set / license_package mirror the installed set so the
-- sequence/hash anti-replay guard and package listing can be read without re-verifying.
-- Only the privileged/migrator role writes these tables (like instance_license);
-- cendoryx_app keeps SELECT only (dev/app-role.sql).

CREATE TABLE IF NOT EXISTS license_set (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    format_version integer NOT NULL CHECK (format_version IN (2, 3)),
    set_id uuid NOT NULL,
    sequence bigint NOT NULL CHECK (sequence >= 0),
    key_id text NOT NULL DEFAULT '',
    issued_at timestamptz NOT NULL,
    canonical_sha256 text NOT NULL DEFAULT '',
    converted_from_v2 boolean NOT NULL DEFAULT false,
    grace_forfeited_until timestamptz,
    notice_ack_at timestamptz,
    signed_file jsonb NOT NULL,
    installed_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS license_package (
    package_id uuid PRIMARY KEY,
    set_sequence bigint NOT NULL,
    kind text NOT NULL CHECK (kind IN ('base','seats','edition','trial')),
    seats integer NOT NULL CHECK (seats BETWEEN 1 AND 1000000),
    edition text NOT NULL CHECK (edition IN ('essential','professional','enterprise')),
    term text NOT NULL CHECK (term IN ('monthly','annual','perpetual')),
    issued_at timestamptz NOT NULL,
    expires_at timestamptz,
    maintenance_until timestamptz,
    CHECK (kind <> 'edition' OR seats = 1)
);

-- Deterministic package_id for the base package projected from a legacy v2 license:
-- uuid v5 over "<lowercase instance_id>:<issued_at UTC RFC3339Nano>". uuid-ossp is
-- trusted and already used by the central migration 0015; it is created here too so
-- the MDM backfill can run standalone. The UUID namespace matches
-- license.LegacyPackageNamespaceUUID.
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

CREATE OR REPLACE FUNCTION license_legacy_package_id(instance_id text, issued_at timestamptz) RETURNS uuid
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT uuid_generate_v5(
        '6f9f2c1a-4e6b-4d3a-9c2e-1a7b8c9d0e1f'::uuid,
        lower(btrim(instance_id)) || ':' || regexp_replace(
            to_char(issued_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US'),
            '\.?0+$', '', 'g') || 'Z'
    );
$$;

-- One-time backfill: an existing v2 license.signed_file becomes set format_version=2,
-- sequence=0 with one base package. The v2 file itself is not modified. Idempotent:
-- ON CONFLICT (singleton) DO NOTHING.
INSERT INTO license_set (singleton, format_version, set_id, sequence, key_id, issued_at, canonical_sha256, signed_file, installed_at)
SELECT true, 2,
       (v->'license'->>'instance_id')::uuid,
       0,
       COALESCE(v->'license'->>'key_id', ''),
       (v->'license'->>'issued_at')::timestamptz,
       '',
       v,
       now()
FROM (
    SELECT value AS v FROM instance_settings WHERE key = 'license.signed_file'
) src
WHERE (v->'license'->>'instance_id') ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
  AND (v->'license'->>'issued_at') IS NOT NULL
  AND (v->'license'->>'seats') IS NOT NULL
  AND (v->'license'->>'edition') IS NOT NULL
  AND (v->'license'->>'term') IS NOT NULL
ON CONFLICT (singleton) DO NOTHING;

INSERT INTO license_package (package_id, set_sequence, kind, seats, edition, term, issued_at, expires_at, maintenance_until)
SELECT license_legacy_package_id(s.set_id::text, s.issued_at), 0, 'base',
       (s.signed_file->'license'->>'seats')::integer,
       s.signed_file->'license'->>'edition',
       s.signed_file->'license'->>'term',
       (s.signed_file->'license'->>'issued_at')::timestamptz,
       NULLIF(s.signed_file->'license'->>'expires_at', '')::timestamptz,
       NULLIF(s.signed_file->'license'->>'maintenance_until', '')::timestamptz
FROM license_set s
WHERE s.singleton AND s.format_version = 2 AND s.sequence = 0
ON CONFLICT (package_id) DO NOTHING;
