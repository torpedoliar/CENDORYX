-- Admin authentication (Fase 0). Apply once, transactionally, as the migration owner.
--
-- admin_user and admin_session deliberately do NOT use row-level security:
--   * login must resolve an account before any tenant context exists;
--   * a session row is a bearer capability keyed by a 256-bit hashed token;
--   * neither table holds device, operator or custody data;
--   * no endpoint lists or searches these tables (verified by tests).
-- Every other table keeps tenant-scoped RLS from migration 0001. The API must still
-- connect with a least-privilege role that has only the verbs it needs.
BEGIN;

CREATE TABLE public.admin_user (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    email text NOT NULL CHECK (length(btrim(email)) > 3 AND position($$@$$ in email) > 1),
    display_name text NOT NULL CHECK (length(btrim(display_name)) > 0),
    password_hash text NOT NULL,
    totp_secret text NOT NULL,
    role text NOT NULL CHECK (role IN ('owner', 'admin', 'operator_manager', 'helpdesk', 'viewer')),
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id)
);
-- Admin emails are unique platform-wide for Fase 0 so login can resolve a tenant
-- without a tenant selector. Documented limitation; revisit before partner onboarding.
CREATE UNIQUE INDEX admin_user_email_unique ON public.admin_user (lower(email));
CREATE INDEX admin_user_tenant_idx ON public.admin_user (tenant_id);

CREATE TABLE public.admin_session (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    admin_user_id uuid NOT NULL REFERENCES public.admin_user(id) ON DELETE CASCADE,
    -- SHA-256 of a 256-bit random bearer token. The raw token is never stored.
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    CHECK (expires_at > created_at)
);
CREATE INDEX admin_session_active_idx ON public.admin_session (admin_user_id, expires_at)
    WHERE revoked_at IS NULL;

-- Sessions are short-lived; expired rows are removed by the application on lookup.
COMMIT;
