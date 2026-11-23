-- License Server core schema (pilot plan Task 12): expand-only on top of 0001_central.sql.
-- Operators authenticate with password + mandatory TOTP (2FA). Authority private keys and
-- operator TOTP seeds are stored AES-256-GCM encrypted under the installation master key.

CREATE TABLE license_authority_key (
    key_id text PRIMARY KEY CHECK (length(key_id) > 0 AND length(key_id) <= 64),
    public_key text NOT NULL,
    private_key_sealed text NOT NULL,
    active boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX license_authority_key_one_active_idx
    ON license_authority_key (active)
    WHERE active;

CREATE TABLE license_operator (
    id uuid PRIMARY KEY,
    email text NOT NULL UNIQUE CHECK (email = lower(btrim(email)) AND length(email) > 0),
    display_name text NOT NULL CHECK (length(btrim(display_name)) > 0),
    role text NOT NULL CHECK (role IN ('owner', 'operator', 'viewer')),
    password_hash text NOT NULL,
    totp_secret_sealed text NOT NULL,
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE license_operator_session (
    token_hash bytea PRIMARY KEY,
    operator_id uuid NOT NULL REFERENCES license_operator(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX license_operator_session_operator_idx ON license_operator_session (operator_id);
CREATE INDEX license_operator_session_expires_idx ON license_operator_session (expires_at);

CREATE TABLE license_login_throttle (
    key_hash bytea PRIMARY KEY,
    failures integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
    last_failure_at timestamptz,
    locked_until timestamptz
);

CREATE TABLE license_customer (
    id uuid PRIMARY KEY,
    name text NOT NULL CHECK (length(btrim(name)) > 0),
    contact_name text NOT NULL DEFAULT '',
    contact_email text NOT NULL DEFAULT '',
    notes text NOT NULL DEFAULT '',
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE license_installation (
    id uuid PRIMARY KEY,
    customer_id uuid NOT NULL REFERENCES license_customer(id) ON DELETE RESTRICT,
    name text NOT NULL DEFAULT '',
    platform text NOT NULL DEFAULT '',
    region text NOT NULL DEFAULT '',
    public_key text NOT NULL,
    key_fingerprint text NOT NULL CHECK (length(key_fingerprint) = 64),
    server_version text NOT NULL DEFAULT '',
    agent_version text NOT NULL DEFAULT '',
    device_count integer NOT NULL DEFAULT 0 CHECK (device_count >= 0),
    seats_used integer NOT NULL DEFAULT 0 CHECK (seats_used >= 0),
    license_state text NOT NULL DEFAULT 'unlicensed',
    last_checkin_at timestamptz,
    last_ip text NOT NULL DEFAULT '',
    duplicate_warning boolean NOT NULL DEFAULT false,
    duplicate_warning_reason text NOT NULL DEFAULT '',
    duplicate_warning_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX license_installation_customer_idx ON license_installation (customer_id);
CREATE INDEX license_installation_checkin_idx ON license_installation (last_checkin_at DESC);

CREATE TABLE license_activation_code (
    id uuid PRIMARY KEY,
    customer_id uuid NOT NULL REFERENCES license_customer(id) ON DELETE CASCADE,
    code_hash text NOT NULL UNIQUE,
    code_prefix text NOT NULL,
    label text NOT NULL DEFAULT '',
    seats integer NOT NULL CHECK (seats >= 1 AND seats <= 1000000),
    edition text NOT NULL CHECK (edition IN ('essential', 'professional', 'enterprise')),
    term text NOT NULL CHECK (term IN ('monthly', 'annual', 'perpetual')),
    duration_months integer NOT NULL DEFAULT 12 CHECK (duration_months >= 0 AND duration_months <= 120),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    used_by_installation_id uuid REFERENCES license_installation(id) ON DELETE SET NULL,
    revoked_at timestamptz,
    created_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX license_activation_code_customer_idx ON license_activation_code (customer_id, created_at DESC);
CREATE INDEX license_activation_code_expires_idx ON license_activation_code (expires_at);

CREATE TABLE license_issued (
    id uuid PRIMARY KEY,
    installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
    key_id text NOT NULL REFERENCES license_authority_key(key_id) ON DELETE RESTRICT,
    format_version integer NOT NULL DEFAULT 2,
    seats integer NOT NULL CHECK (seats >= 1 AND seats <= 1000000),
    edition text NOT NULL CHECK (edition IN ('essential', 'professional', 'enterprise')),
    term text NOT NULL CHECK (term IN ('monthly', 'annual', 'perpetual')),
    issued_at timestamptz NOT NULL,
    expires_at timestamptz,
    maintenance_until timestamptz,
    signed_file jsonb NOT NULL,
    revoked_at timestamptz,
    revoked_reason text NOT NULL DEFAULT '',
    revoked_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
    issued_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX license_issued_installation_idx ON license_issued (installation_id, issued_at DESC, created_at DESC);

CREATE TABLE license_audit_log (
    id bigserial PRIMARY KEY,
    occurred_at timestamptz NOT NULL DEFAULT now(),
    actor_type text NOT NULL,
    actor_id text NOT NULL DEFAULT '',
    actor_label text NOT NULL DEFAULT '',
    action text NOT NULL,
    target_type text NOT NULL DEFAULT '',
    target_id text NOT NULL DEFAULT '',
    details jsonb NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX license_audit_log_occurred_idx ON license_audit_log (occurred_at DESC, id DESC);
