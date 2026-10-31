-- Cendoryx Fase 0 (PostgreSQL 14+). Apply once, transactionally, as a dedicated
-- migration owner. No extensions, roles, grants, storage buckets or unrelated domains.
-- Deployment: use a separate NOLOGIN table-owning role and a non-owner application
-- role without SUPERUSER/BYPASSRLS/CREATEROLE or membership in the owner role.
-- Grant only needed table/sequence privileges to the application role; grant no
-- write access to partner/tenant except via a separately audited provisioning path.
-- REVOKE any pre-existing broad PUBLIC grants. Never connect the API as table owner.
-- SET LOCAL app.tenant_id = '<verified tenant UUID>' inside each request transaction,
-- after authenticating and authorizing that tenant. Reset/pool hygiene is essential.
-- Missing/empty context matches no row; malformed UUID errors rather than opening
-- access. A custom PostgreSQL GUC is caller-settable: RLS here does NOT defend
-- against clients with arbitrary SQL execution on the application connection; do not
-- expose raw SQL or credentials, and authorize the context in the trusted API.
BEGIN;

CREATE TABLE public.partner (
    id uuid PRIMARY KEY,
    name text NOT NULL CHECK (length(btrim(name)) > 0),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.tenant (
    id uuid PRIMARY KEY,
    partner_id uuid NOT NULL REFERENCES public.partner(id) ON DELETE RESTRICT,
    name text NOT NULL CHECK (length(btrim(name)) > 0),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tenant_partner_idx ON public.tenant (partner_id);

CREATE TABLE public.site (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    name text NOT NULL CHECK (length(btrim(name)) > 0),
    time_zone text NOT NULL CHECK (length(btrim(time_zone)) > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, name)
);
CREATE INDEX site_tenant_idx ON public.site (tenant_id);

CREATE TABLE public.device_group (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    site_id uuid NOT NULL,
    name text NOT NULL CHECK (length(btrim(name)) > 0),
    device_mode text NOT NULL CHECK (device_mode IN ('dedicated', 'shared_login', 'shared_anonymous')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, site_id, id),
    UNIQUE (tenant_id, site_id, name),
    FOREIGN KEY (tenant_id, site_id) REFERENCES public.site(tenant_id, id) ON DELETE RESTRICT
);
CREATE INDEX device_group_site_idx ON public.device_group (tenant_id, site_id);

CREATE TABLE public.device (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    site_id uuid NOT NULL,
    group_id uuid NOT NULL,
    platform text NOT NULL CHECK (platform IN ('android', 'windows')),
    serial_number text,
    enrolled_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz,
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, site_id, id),
    -- A group and a device cannot disagree on either tenant or site.
    FOREIGN KEY (tenant_id, site_id, group_id)
        REFERENCES public.device_group(tenant_id, site_id, id) ON DELETE RESTRICT,
    CHECK (serial_number IS NULL OR length(btrim(serial_number)) > 0)
);
CREATE UNIQUE INDEX device_serial_unique ON public.device (tenant_id, platform, serial_number)
    WHERE serial_number IS NOT NULL;
CREATE INDEX device_group_idx ON public.device (tenant_id, site_id, group_id);

CREATE TABLE public.operator (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    site_id uuid NOT NULL,
    employee_id text NOT NULL CHECK (length(btrim(employee_id)) > 0),
    name text NOT NULL CHECK (length(btrim(name)) > 0),
    department text,
    active boolean NOT NULL DEFAULT true,
    preferred_language text,
    -- Only a derived verifier, never a raw PIN; null when PIN is disabled.
    pin_verifier text,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, site_id, id),
    UNIQUE (tenant_id, employee_id),
    FOREIGN KEY (tenant_id, site_id) REFERENCES public.site(tenant_id, id) ON DELETE RESTRICT
);
CREATE INDEX operator_site_idx ON public.operator (tenant_id, site_id);

CREATE TABLE public.shift_session (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    site_id uuid NOT NULL,
    device_id uuid NOT NULL,
    operator_id uuid NOT NULL,
    -- Client-generated id deduplicates offline replay on the same device.
    client_event_id uuid NOT NULL,
    started_at timestamptz NOT NULL,
    ended_at timestamptz,
    close_reason text,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, device_id, client_event_id),
    FOREIGN KEY (tenant_id, site_id, device_id)
        REFERENCES public.device(tenant_id, site_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (tenant_id, site_id, operator_id)
        REFERENCES public.operator(tenant_id, site_id, id) ON DELETE RESTRICT,
    CHECK (ended_at IS NULL OR ended_at >= started_at),
    CHECK ((ended_at IS NULL AND close_reason IS NULL) OR
           (ended_at IS NOT NULL AND close_reason IS NOT NULL))
);
-- Enforces one current device per operator and one current operator per device.
-- Offline conflict resolution must close the prior session transactionally; an
-- untrusted old replay cannot silently reopen a second current session.
CREATE UNIQUE INDEX shift_session_active_device ON public.shift_session (tenant_id, device_id)
    WHERE ended_at IS NULL;
CREATE UNIQUE INDEX shift_session_active_operator ON public.shift_session (tenant_id, operator_id)
    WHERE ended_at IS NULL;
CREATE INDEX shift_session_history_device ON public.shift_session (tenant_id, device_id, started_at DESC);
CREATE INDEX shift_session_history_operator ON public.shift_session (tenant_id, operator_id, started_at DESC);

CREATE TABLE public.policy (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    group_id uuid NOT NULL,
    name text NOT NULL CHECK (length(btrim(name)) > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, group_id),
    FOREIGN KEY (tenant_id, group_id) REFERENCES public.device_group(tenant_id, id) ON DELETE RESTRICT
);

CREATE TABLE public.policy_version (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    policy_id uuid NOT NULL,
    version_number integer NOT NULL CHECK (version_number > 0),
    state text NOT NULL CHECK (state IN ('draft', 'published')),
    rules jsonb NOT NULL CHECK (jsonb_typeof(rules) = 'object'),
    published_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, policy_id, version_number),
    FOREIGN KEY (tenant_id, policy_id) REFERENCES public.policy(tenant_id, id) ON DELETE RESTRICT,
    CHECK ((state = 'draft' AND published_at IS NULL) OR
           (state = 'published' AND published_at IS NOT NULL))
);
-- Exactly one editable draft; publishing and immutability of published rows
-- require a trusted service transaction and restricted UPDATE privileges.
CREATE UNIQUE INDEX policy_version_one_draft ON public.policy_version (tenant_id, policy_id)
    WHERE state = 'draft';
CREATE INDEX policy_version_latest ON public.policy_version (tenant_id, policy_id, version_number DESC)
    WHERE state = 'published';

CREATE TABLE public.enrollment_token (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    group_id uuid NOT NULL,
    -- Hash of a cryptographically random, high-entropy bearer token; never store
    -- token plaintext or log its QR payload. Global uniqueness avoids ambiguity.
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    server_address text NOT NULL CHECK (length(btrim(server_address)) > 0),
    wifi_ssid text,
    -- Optional application-encrypted Wi-Fi secret; encryption keys live outside DB.
    wifi_password_ciphertext bytea,
    expires_at timestamptz,
    max_uses integer CHECK (max_uses > 0),
    uses_count integer NOT NULL DEFAULT 0 CHECK (uses_count >= 0),
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, group_id) REFERENCES public.device_group(tenant_id, id) ON DELETE RESTRICT,
    CHECK (wifi_password_ciphertext IS NULL OR wifi_ssid IS NOT NULL),
    CHECK (max_uses IS NULL OR uses_count <= max_uses),
    CHECK (expires_at IS NULL OR expires_at > created_at)
);
-- Redemption must atomically check revoked_at, expires_at and remaining uses,
-- increment uses_count, and insert the device under the token's own tenant/group.
CREATE INDEX enrollment_token_group_idx ON public.enrollment_token (tenant_id, group_id);

CREATE TABLE public.command (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    device_id uuid NOT NULL,
    idempotency_key text NOT NULL CHECK (length(btrim(idempotency_key)) > 0),
    command_type text NOT NULL CHECK (length(btrim(command_type)) > 0),
    payload jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
    status text NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'sent', 'acknowledged', 'succeeded', 'failed')),
    created_at timestamptz NOT NULL DEFAULT now(),
    sent_at timestamptz,
    acknowledged_at timestamptz,
    finished_at timestamptz,
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, device_id, idempotency_key),
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device(tenant_id, id) ON DELETE RESTRICT,
    CHECK (finished_at IS NULL OR status IN ('succeeded', 'failed'))
);
CREATE INDEX command_pending_idx ON public.command (tenant_id, device_id, created_at)
    WHERE status IN ('queued', 'sent', 'acknowledged');

CREATE TABLE public.audit_event (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    device_id uuid,
    actor_type text NOT NULL CHECK (length(btrim(actor_type)) > 0),
    actor_identifier text NOT NULL CHECK (length(btrim(actor_identifier)) > 0),
    action text NOT NULL CHECK (length(btrim(action)) > 0),
    details jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(details) = 'object'),
    occurred_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device(tenant_id, id) ON DELETE RESTRICT
);
CREATE INDEX audit_event_tenant_time ON public.audit_event (tenant_id, occurred_at DESC);
-- Append-only for application role: grant only SELECT and INSERT, never UPDATE,
-- DELETE or TRUNCATE. Owners/superusers can still alter rows; use segregated
-- ownership, controlled migrations and external tamper-evident export for assurance.

CREATE TABLE public.app_release (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    package_name text NOT NULL CHECK (length(btrim(package_name)) > 0),
    version_name text NOT NULL CHECK (length(btrim(version_name)) > 0),
    version_code bigint NOT NULL CHECK (version_code > 0),
    min_sdk integer NOT NULL CHECK (min_sdk > 0),
    target_sdk integer NOT NULL CHECK (target_sdk >= min_sdk),
    channel text NOT NULL CHECK (channel IN ('pilot', 'stable')),
    state text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'published')),
    required boolean NOT NULL DEFAULT false,
    release_notes text,
    object_key text,
    size_bytes bigint CHECK (size_bytes > 0),
    sha256 bytea CHECK (sha256 IS NULL OR octet_length(sha256) = 32),
    signing_cert_sha256 bytea CHECK (signing_cert_sha256 IS NULL OR octet_length(signing_cert_sha256) = 32),
    manifest_verified_at timestamptz,
    published_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, package_name, version_code),
    CHECK ((state = 'draft' AND published_at IS NULL) OR
           (state = 'published' AND published_at IS NOT NULL AND
            object_key IS NOT NULL AND length(btrim(object_key)) > 0 AND
            size_bytes IS NOT NULL AND sha256 IS NOT NULL AND
            signing_cert_sha256 IS NOT NULL AND manifest_verified_at IS NOT NULL))
);
CREATE INDEX app_release_latest ON public.app_release
    (tenant_id, package_name, channel, version_code DESC) WHERE state = 'published';
-- object_key is a private storage identifier, not a public URL. The backend must
-- independently verify APK manifest/certificate/checksum and pin signing identity
-- per package before publishing; SQL cannot verify binaries or safe rollout order.

-- PostgreSQL table ownership bypasses ordinary RLS unless FORCE is set; avoid
-- SECURITY DEFINER API paths and never grant BYPASSRLS to the runtime role.
ALTER TABLE public.partner ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.partner FORCE ROW LEVEL SECURITY;
ALTER TABLE public.tenant ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.tenant FORCE ROW LEVEL SECURITY;
ALTER TABLE public.site ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.site FORCE ROW LEVEL SECURITY;
ALTER TABLE public.device_group ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.device_group FORCE ROW LEVEL SECURITY;
ALTER TABLE public.device ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.device FORCE ROW LEVEL SECURITY;
ALTER TABLE public.operator ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.operator FORCE ROW LEVEL SECURITY;
ALTER TABLE public.shift_session ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.shift_session FORCE ROW LEVEL SECURITY;
ALTER TABLE public.policy ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.policy FORCE ROW LEVEL SECURITY;
ALTER TABLE public.policy_version ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.policy_version FORCE ROW LEVEL SECURITY;
ALTER TABLE public.enrollment_token ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.enrollment_token FORCE ROW LEVEL SECURITY;
ALTER TABLE public.command ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.command FORCE ROW LEVEL SECURITY;
ALTER TABLE public.audit_event ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.audit_event FORCE ROW LEVEL SECURITY;
ALTER TABLE public.app_release ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.app_release FORCE ROW LEVEL SECURITY;

-- Partner/tenant provisioning needs a separately authorized, audited privileged
-- path: ordinary tenant connections only see their own parent and tenant rows.
CREATE POLICY partner_select_tenant ON public.partner FOR SELECT USING (
    EXISTS (SELECT 1 FROM public.tenant t WHERE t.partner_id = partner.id
        AND t.id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
);
CREATE POLICY tenant_select_self ON public.tenant FOR SELECT USING (
    id = NULLIF(current_setting('app.tenant_id', true), '')::uuid
);

CREATE POLICY site_tenant_isolation ON public.site
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY device_group_tenant_isolation ON public.device_group
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY device_tenant_isolation ON public.device
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY operator_tenant_isolation ON public.operator
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY shift_session_tenant_isolation ON public.shift_session
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY policy_tenant_isolation ON public.policy
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY policy_version_tenant_isolation ON public.policy_version
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY enrollment_token_tenant_isolation ON public.enrollment_token
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY command_tenant_isolation ON public.command
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY audit_event_select_tenant ON public.audit_event FOR SELECT
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY audit_event_insert_tenant ON public.audit_event FOR INSERT
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY app_release_tenant_isolation ON public.app_release
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

COMMIT;
