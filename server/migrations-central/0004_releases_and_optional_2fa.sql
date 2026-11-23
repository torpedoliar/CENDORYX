-- Signed release storage, CI publisher tokens, and optional 2FA for License Server operators (Task 15).
-- Expand-only: totp_secret_sealed remains NOT NULL with DEFAULT '' so N-1 binaries keep scanning cleanly.

ALTER TABLE license_operator
    ALTER COLUMN totp_secret_sealed SET DEFAULT '';

CREATE TABLE license_release_token (
    id uuid PRIMARY KEY,
    label text NOT NULL CHECK (length(btrim(label)) > 0),
    token_prefix text NOT NULL,
    token_hash bytea NOT NULL UNIQUE,
    created_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
    revoked_at timestamptz,
    last_used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX license_release_token_created_idx ON license_release_token (created_at DESC);

CREATE TABLE license_release (
    id uuid PRIMARY KEY,
    product text NOT NULL CHECK (product IN ('cendoryx', 'cendoryx-license-server')),
    version text NOT NULL CHECK (length(btrim(version)) > 0),
    channel text NOT NULL CHECK (channel IN ('pilot', 'stable')),
    min_from_version text NOT NULL DEFAULT '',
    release_notes text NOT NULL DEFAULT '',
    released_at timestamptz NOT NULL,
    signer_key_id text NOT NULL,
    verified boolean NOT NULL DEFAULT false,
    android_package text NOT NULL DEFAULT '',
    android_version_code bigint NOT NULL DEFAULT 0 CHECK (android_version_code >= 0),
    android_version_name text NOT NULL DEFAULT '',
    android_sig_checksum text NOT NULL DEFAULT '',
    manifest_json jsonb NOT NULL,
    artifacts_json jsonb NOT NULL,
    storage_rel_dir text NOT NULL DEFAULT '',
    uploaded_by text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (product, version)
);

CREATE INDEX license_release_product_created_idx ON license_release (product, created_at DESC);
