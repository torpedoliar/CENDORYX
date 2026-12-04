-- 0059_enrollment_rejections.sql — P2: operator-visible enrollment rejection records
-- scoped per tenant and token, coalesced within a cooldown window, with 30-day retention.
BEGIN;

CREATE TABLE IF NOT EXISTS public.enrollment_rejection (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    token_id uuid NOT NULL,
    category text NOT NULL CHECK (category IN ('token', 'device', 'license')),
    reason_code text NOT NULL CHECK (reason_code IN (
        'token_expired', 'token_revoked', 'token_exhausted', 'group_not_found',
        'seat_limit_reached', 'device_already_enrolled', 'device_serial_conflict',
        'device_site_mismatch', 'device_credential_in_use'
    )),
    serial_hint text NOT NULL DEFAULT '',
    occurred_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    attempt_count integer NOT NULL DEFAULT 1 CHECK (attempt_count >= 1),
    FOREIGN KEY (tenant_id, token_id) REFERENCES public.enrollment_token(tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS enrollment_rejection_token_time
    ON public.enrollment_rejection (tenant_id, token_id, last_seen_at DESC, occurred_at DESC);

CREATE INDEX IF NOT EXISTS enrollment_rejection_coalesce_idx
    ON public.enrollment_rejection (tenant_id, token_id, reason_code, serial_hint, occurred_at DESC);

CREATE INDEX IF NOT EXISTS enrollment_rejection_retention_idx
    ON public.enrollment_rejection (tenant_id, last_seen_at);

ALTER TABLE public.enrollment_rejection ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.enrollment_rejection FORCE ROW LEVEL SECURITY;

CREATE POLICY enrollment_rejection_select_tenant ON public.enrollment_rejection
    FOR SELECT USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

CREATE POLICY enrollment_rejection_insert_tenant ON public.enrollment_rejection
    FOR INSERT WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

CREATE POLICY enrollment_rejection_update_tenant ON public.enrollment_rejection
    FOR UPDATE USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

CREATE POLICY enrollment_rejection_delete_tenant ON public.enrollment_rejection
    FOR DELETE USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

COMMIT;
