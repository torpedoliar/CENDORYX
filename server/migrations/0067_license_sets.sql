-- ADR 0066 Fase A: current license set projection on the MDM (v3 license sets).
-- Expand-only: instance_settings['license.signed_file'] stays the authoritative MDM
-- license artifact (priority 1 of ResolveEffectiveLicense); license_set / license_package
-- mirror the installed set so the sequence/hash anti-replay guard and package listing can
-- be read without re-verifying. The migration backfill also covers an activation stored
-- only in instance_license (priority 2, CLI activation), and skips v1 artifacts.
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
    CHECK (kind <> 'edition' OR seats = 1),
    CHECK (term = 'perpetual' OR expires_at IS NOT NULL),
    CHECK (term <> 'perpetual' OR maintenance_until IS NOT NULL)
);

-- Deterministic package_id for the base package projected from a legacy v2 license:
-- uuid v5 over "<lowercase instance_id>:<issued_at UTC, truncated to microseconds,
-- RFC3339Nano>". uuid-ossp is trusted and already used by central migration 0015; it is
-- created here too so the MDM backfill can run standalone. The UUID namespace matches
-- license.LegacyPackageNamespaceUUID and the helpers mirror license.LegacyPackageIDName.
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

CREATE OR REPLACE FUNCTION license_legacy_issued_text(raw text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT CASE
        WHEN m[2] IS NULL OR rtrim(left(m[2], 6), '0') = '' THEN
            to_char((m[1] || m[3])::timestamptz AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS') || 'Z'
        ELSE
            to_char((m[1] || m[3])::timestamptz AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS') || '.' || rtrim(left(m[2], 6), '0') || 'Z'
    END
    FROM (SELECT regexp_match(raw, '^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?(Z|[+-]\d{2}:\d{2})$') AS m) p
    WHERE raw ~ '^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})$'
$$;

CREATE OR REPLACE FUNCTION license_legacy_ts(raw text) RETURNS timestamptz
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT license_legacy_issued_text(raw)::timestamptz
$$;

CREATE OR REPLACE FUNCTION license_legacy_package_id(instance_id text, issued_text text) RETURNS uuid
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT uuid_generate_v5(
        '6f9f2c1a-4e6b-4d3a-9c2e-1a7b8c9d0e1f'::uuid,
        lower(btrim(instance_id)) || ':' || license_legacy_issued_text(issued_text)
    );
$$;

-- One-time backfill: the installed legacy v2 artifact becomes set format_version=2,
-- sequence=0 with one base package. The source priority mirrors ResolveEffectiveLicense
-- (store/license.go): priority 1 is instance_settings['license.signed_file'] (stored
-- shape {"license": {...}, "signature": ...}); ONLY when that key is absent does
-- priority 2 apply — the singleton instance_license row (license_payload = the canonical
-- payload). Source selection happens BEFORE the format check: a present priority-1
-- artifact wins the slot even when it is not a v2 payload (e.g. v1 or corrupt), in which
-- case nothing is projected and priority 2 is NOT consulted. Only valid v2 payloads
-- (format_version = 2 with the required fields) are projected; the stored artifact itself
-- is not modified. Idempotent: ON CONFLICT (singleton) DO NOTHING.
INSERT INTO license_set (singleton, format_version, set_id, sequence, key_id, issued_at, canonical_sha256, signed_file, installed_at)
SELECT true, 2,
       (c.doc->'license'->>'instance_id')::uuid,
       0,
       COALESCE(c.doc->'license'->>'key_id', ''),
       license_legacy_ts(c.doc->'license'->>'issued_at'),
       '',
       c.doc,
       now()
FROM (
    SELECT src.doc
    FROM (
        SELECT jsonb_build_object('license', value->'license', 'signature', value->>'signature') AS doc, 0 AS prio
        FROM instance_settings WHERE key = 'license.signed_file'
        UNION ALL
        SELECT jsonb_build_object('license', license_payload, 'signature', signature) AS doc, 1 AS prio
        FROM instance_license WHERE singleton
    ) src
    WHERE src.prio = (
        -- Highest-priority source that exists at all (0 = signed_file present, else 1).
        SELECT MIN(x.prio) FROM (
            SELECT 0 AS prio WHERE EXISTS (SELECT 1 FROM instance_settings WHERE key = 'license.signed_file')
            UNION ALL
            SELECT 1 AS prio WHERE EXISTS (SELECT 1 FROM instance_license WHERE singleton)
        ) x
    )
      AND (src.doc->'license'->>'instance_id') ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
      AND (src.doc->'license'->>'issued_at') IS NOT NULL
      AND (src.doc->'license'->>'seats') IS NOT NULL
      AND (src.doc->'license'->>'edition') IS NOT NULL
      AND (src.doc->'license'->>'term') IS NOT NULL
      AND (src.doc->'license'->>'format_version') = '2'
    LIMIT 1
) c
ON CONFLICT (singleton) DO NOTHING;

INSERT INTO license_package (package_id, set_sequence, kind, seats, edition, term, issued_at, expires_at, maintenance_until)
SELECT license_legacy_package_id(s.set_id::text, s.signed_file->'license'->>'issued_at'), 0, 'base',
       (s.signed_file->'license'->>'seats')::integer,
       s.signed_file->'license'->>'edition',
       s.signed_file->'license'->>'term',
       license_legacy_ts(s.signed_file->'license'->>'issued_at'),
       license_legacy_ts(s.signed_file->'license'->>'expires_at'),
       license_legacy_ts(s.signed_file->'license'->>'maintenance_until')
FROM license_set s
WHERE s.singleton AND s.format_version = 2 AND s.sequence = 0
ON CONFLICT (package_id) DO NOTHING;
