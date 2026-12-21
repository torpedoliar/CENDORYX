-- ADR 0066 Fase A: stacked license packages (v3 set) on the License Server.
-- Expand-only: existing v2 tables/columns keep working for MDM < 0.3.0 and for the
-- N-1 License Server binary, which never reads the new tables.
--
-- The signed v3 set is stored as a row of license_license_set (sequence 0 = backfill of
-- a legacy v2 license; v3 sets start at sequence 1, UNIQUE per installation). The
-- license_package rows are the queryable projection of the packages currently in the
-- latest set (ended_at marks void/trial-superseded packages); the signed file in the
-- set row stays the source of truth.

BEGIN;

CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

CREATE TABLE IF NOT EXISTS license_license_set (
    id uuid PRIMARY KEY,
    installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
    sequence bigint NOT NULL CHECK (sequence >= 0),
    key_id text NOT NULL REFERENCES license_authority_key(key_id) ON DELETE RESTRICT,
    format_version integer NOT NULL CHECK (format_version IN (2, 3)),
    issued_at timestamptz NOT NULL,
    signed_file jsonb NOT NULL,
    sha256 text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '',
    issued_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (installation_id, sequence)
);

CREATE INDEX IF NOT EXISTS license_license_set_inst_idx
    ON license_license_set (installation_id, sequence DESC);

CREATE TABLE IF NOT EXISTS license_package (
    id uuid PRIMARY KEY,
    installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('base','seats','edition','trial')),
    seats integer NOT NULL CHECK (seats BETWEEN 1 AND 1000000),
    edition text NOT NULL CHECK (edition IN ('essential','professional','enterprise')),
    term text NOT NULL CHECK (term IN ('monthly','annual','perpetual')),
    issued_at timestamptz NOT NULL,
    expires_at timestamptz,
    maintenance_until timestamptz,
    ended_at timestamptz,
    ended_reason text NOT NULL DEFAULT '' CHECK (ended_reason IN ('', 'void', 'trial_superseded')),
    ended_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
    ended_set_id uuid REFERENCES license_license_set(id) ON DELETE SET NULL,
    created_set_id uuid REFERENCES license_license_set(id) ON DELETE SET NULL,
    updated_set_id uuid REFERENCES license_license_set(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (kind <> 'edition' OR seats = 1),
    CHECK (term = 'perpetual' OR expires_at IS NOT NULL),
    CHECK (term <> 'perpetual' OR maintenance_until IS NOT NULL)
);

CREATE UNIQUE INDEX IF NOT EXISTS license_package_one_base
    ON license_package (installation_id) WHERE kind = 'base' AND ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS license_package_one_edition
    ON license_package (installation_id) WHERE kind = 'edition' AND ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS license_package_one_trial
    ON license_package (installation_id) WHERE kind = 'trial' AND ended_at IS NULL;
CREATE INDEX IF NOT EXISTS license_package_inst_idx
    ON license_package (installation_id) WHERE ended_at IS NULL;

ALTER TABLE license_installation
    ADD COLUMN IF NOT EXISTS supports_v3 boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS last_sequence bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS trial_used_at timestamptz,
    ADD COLUMN IF NOT EXISTS mdm_installed_sequence bigint,
    ADD COLUMN IF NOT EXISTS mdm_installed_sha256 text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS legacy_mdm_on_v3 boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS converted_v3_at timestamptz,
    ADD COLUMN IF NOT EXISTS grace_forfeited_until timestamptz;

-- Canonical text of a signed-file timestamp for the deterministic legacy package_id.
-- It mirrors license.LegacyPackageIDName (Go): issued_at converted to UTC, truncated to
-- microseconds (never rounded) and formatted like Go time.RFC3339Nano (trailing zeros of
-- the fraction stripped, dot dropped when the fraction is zero). It works on the raw JSON
-- text because a ::timestamptz cast of nanosecond digits rounds them.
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

-- Same truncation for the stored timestamptz columns (pgx also truncates nanoseconds when
-- it encodes time.Time, so Go-inserted and SQL-backfilled rows carry equal instants).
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

-- Backfill (idempotent): the single LATEST license_issued row of each installation (same
-- ordering as GetInstallation/ListInstallationLicenses: issued_at DESC, created_at DESC,
-- non-revoked first, id DESC) is projected as set format_version=2, sequence=0 with one
-- package. If the latest row is revoked (or not v2) the installation stays unprojected:
-- a revoked installation keeps its revoked state instead of being revived from an older
-- superseded row. A latest trial row is projected as kind='trial' (monthly, essential) so
-- the first paid issue supersedes it instead of colliding on license_package_one_base.
INSERT INTO license_license_set (id, installation_id, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, created_at)
SELECT gen_random_uuid(), l.installation_id, 0, l.key_id, 2, l.issued_at, l.signed_file, '', 'backfill', COALESCE(l.created_at, now())
FROM (
    SELECT DISTINCT ON (i.installation_id) i.*
    FROM license_issued i
    WHERE i.revoked_at IS NULL AND i.format_version = 2
    ORDER BY i.installation_id, i.issued_at DESC, i.created_at DESC, i.id DESC
) l
WHERE NOT EXISTS (
    SELECT 1 FROM license_license_set s WHERE s.installation_id = l.installation_id
)
AND NOT EXISTS (
    -- No row of any kind may sort after l in the canonical "latest" ordering.
    SELECT 1 FROM license_issued n
    WHERE n.installation_id = l.installation_id
      AND (n.issued_at, n.created_at, (n.revoked_at IS NULL), n.id) > (l.issued_at, l.created_at, true, l.id)
)
ON CONFLICT (installation_id, sequence) DO NOTHING;

INSERT INTO license_package (id, installation_id, kind, seats, edition, term, issued_at, expires_at, maintenance_until, ended_reason, created_set_id, created_at, updated_at)
SELECT license_legacy_package_id(s.installation_id::text, s.signed_file->'license'->>'issued_at'),
       s.installation_id,
       CASE WHEN COALESCE(k.kind, '') = 'trial' THEN 'trial' ELSE 'base' END,
       CASE WHEN COALESCE(k.kind, '') = 'trial'
            THEN GREATEST(1, LEAST(1000000, (s.signed_file->'license'->>'seats')::integer))
            ELSE (s.signed_file->'license'->>'seats')::integer END,
       CASE WHEN COALESCE(k.kind, '') = 'trial' THEN 'essential' ELSE s.signed_file->'license'->>'edition' END,
       CASE WHEN COALESCE(k.kind, '') = 'trial' THEN 'monthly' ELSE s.signed_file->'license'->>'term' END,
       license_legacy_ts(s.signed_file->'license'->>'issued_at'),
       license_legacy_ts(s.signed_file->'license'->>'expires_at'),
       license_legacy_ts(s.signed_file->'license'->>'maintenance_until'),
       '', s.id, s.created_at, s.created_at
FROM license_license_set s
LEFT JOIN LATERAL (
    SELECT li.kind FROM license_issued li
    WHERE li.installation_id = s.installation_id AND li.issued_at = s.issued_at AND li.signed_file = s.signed_file
    ORDER BY li.created_at DESC, li.id DESC LIMIT 1
) k ON true
WHERE s.reason = 'backfill' AND s.format_version = 2
  AND (s.signed_file->'license'->>'seats') IS NOT NULL
  AND (s.signed_file->'license'->>'edition') IS NOT NULL
  AND (s.signed_file->'license'->>'term') IS NOT NULL
  AND (s.signed_file->'license'->>'issued_at') IS NOT NULL
ON CONFLICT (id) DO NOTHING;

UPDATE license_installation i
SET trial_used_at = t.first_trial
FROM (
    SELECT installation_id, MIN(created_at) AS first_trial
    FROM license_issued
    WHERE kind = 'trial'
    GROUP BY installation_id
) t
WHERE i.id = t.installation_id AND i.trial_used_at IS NULL;

COMMIT;
