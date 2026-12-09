-- 0010_authority_rotation_states.sql (expand-only, idempotent)
-- Adds two-stage authority key rotation lifecycle states and installation trust capability reporting (PR-A5).

ALTER TABLE license_authority_key
    ADD COLUMN IF NOT EXISTS state text NOT NULL DEFAULT 'active'
        CHECK (state IN ('staged', 'active', 'retired', 'revoked')),
    ADD COLUMN IF NOT EXISTS min_mdm_version text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS prepared_at timestamptz,
    ADD COLUMN IF NOT EXISTS activated_at timestamptz,
    ADD COLUMN IF NOT EXISTS retired_at timestamptz,
    ADD COLUMN IF NOT EXISTS revoked_at timestamptz;

UPDATE license_authority_key
SET state = CASE WHEN active THEN 'active' ELSE 'retired' END,
    activated_at = CASE WHEN active THEN created_at ELSE NULL END,
    retired_at = CASE WHEN NOT active THEN created_at ELSE NULL END
WHERE prepared_at IS NULL
  AND activated_at IS NULL
  AND retired_at IS NULL
  AND revoked_at IS NULL;

ALTER TABLE license_installation
    ADD COLUMN IF NOT EXISTS trusted_key_ids jsonb NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS trust_source text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS trusted_keys_at timestamptz;
