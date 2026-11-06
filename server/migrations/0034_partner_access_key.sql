-- Partner access keys (row 7, T6 follow-up). A partner is the cross-tenant parent that
-- provisions tenants; this gives that parent a read-only HTTP surface to list its own
-- tenants. Authentication is a bearer key (intended for the partner's dashboard, not the
-- tenant-scoped operator path), so the raw key never touches the DB — only its SHA-256.
--
-- partner_key is deliberately NOT row-level-secured, for the same reason admin_session is
-- (migration 0002): the key must be verifiable before any tenant context exists. No
-- endpoint lists or searches it; the runtime role can only SELECT by hash.
CREATE TABLE public.partner_key (
    id uuid PRIMARY KEY,
    partner_id uuid NOT NULL REFERENCES public.partner(id) ON DELETE CASCADE,
    key_hash bytea NOT NULL UNIQUE CHECK (octet_length(key_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);

-- A partner-scoped read: an authenticated partner sees exactly its partner row and only
-- the tenants it provisions. The new app.partner_id GUC is set by the HTTP layer after the
-- key verifies; an unset context matches no row, so a tenant-scoped connection is unchanged.
CREATE POLICY partner_self_view ON public.partner FOR SELECT USING (
    id = NULLIF(current_setting('app.partner_id', true), '')::uuid
);
CREATE POLICY partner_tenant_list ON public.tenant FOR SELECT USING (
    partner_id = NULLIF(current_setting('app.partner_id', true), '')::uuid
);