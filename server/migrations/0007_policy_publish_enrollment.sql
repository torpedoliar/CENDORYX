-- Policy publish and enrollment tokens (ADR 0029). Extends the tables created by 0001;
-- nothing here is a new domain table.
--
-- 1. policy.revision is the optimistic-concurrency token for the draft: every draft save
--    and every publish bumps it, and a writer must present the revision it last read.
-- 2. A published policy_version is immutable. The runtime role needs UPDATE to edit the
--    draft and to flip it to published, so the guard is a trigger rather than a missing
--    grant: once state = 'published' no UPDATE is accepted, and identity columns never
--    move. DELETE is simply not granted to the runtime role (dev/app-role.sql).
-- 3. An enrollment token is fixed at issue. Afterwards it may only be consumed
--    (uses_count up) or revoked (once, finally).
-- 4. Redemption by an agent has no session and so no tenant. A narrow extra RLS policy
--    exposes exactly the one row whose token_hash equals app.enrollment_token_hash; the
--    caller can only name a row by knowing the hash of a 256-bit bearer secret.
BEGIN;

ALTER TABLE public.policy
    ADD COLUMN revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();

CREATE FUNCTION public.policy_version_guard() RETURNS trigger
    LANGUAGE plpgsql SET search_path = pg_catalog, public AS $$
BEGIN
    IF OLD.state = 'published' THEN
        RAISE EXCEPTION 'published policy_version % is immutable', OLD.id
            USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.id <> OLD.id OR NEW.tenant_id <> OLD.tenant_id OR NEW.policy_id <> OLD.policy_id
       OR NEW.version_number <> OLD.version_number OR NEW.created_at <> OLD.created_at THEN
        RAISE EXCEPTION 'policy_version identity columns are immutable'
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;

CREATE TRIGGER policy_version_guard BEFORE UPDATE ON public.policy_version
    FOR EACH ROW EXECUTE FUNCTION public.policy_version_guard();

CREATE FUNCTION public.enrollment_token_guard() RETURNS trigger
    LANGUAGE plpgsql SET search_path = pg_catalog, public AS $$
BEGIN
    IF NEW.id <> OLD.id OR NEW.tenant_id <> OLD.tenant_id OR NEW.group_id <> OLD.group_id
       OR NEW.token_hash <> OLD.token_hash OR NEW.server_address <> OLD.server_address
       OR NEW.wifi_ssid IS DISTINCT FROM OLD.wifi_ssid
       OR NEW.wifi_password_ciphertext IS DISTINCT FROM OLD.wifi_password_ciphertext
       OR NEW.expires_at IS DISTINCT FROM OLD.expires_at
       OR NEW.max_uses IS DISTINCT FROM OLD.max_uses
       OR NEW.created_at <> OLD.created_at THEN
        RAISE EXCEPTION 'enrollment_token is fixed at issue; only use and revocation may change'
            USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.revoked_at IS NOT NULL AND NEW.revoked_at IS DISTINCT FROM OLD.revoked_at THEN
        RAISE EXCEPTION 'enrollment_token revocation is final' USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.uses_count < OLD.uses_count THEN
        RAISE EXCEPTION 'enrollment_token uses_count never decreases' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;

CREATE TRIGGER enrollment_token_guard BEFORE UPDATE ON public.enrollment_token
    FOR EACH ROW EXECUTE FUNCTION public.enrollment_token_guard();

-- Listing newest first per tenant.
CREATE INDEX enrollment_token_tenant_created ON public.enrollment_token (tenant_id, created_at DESC);

-- Redemption scope (see 4 above). Missing or empty GUC matches nothing; malformed hex errors.
CREATE POLICY enrollment_token_redeem_select ON public.enrollment_token FOR SELECT
    USING (token_hash = decode(NULLIF(current_setting('app.enrollment_token_hash', true), ''), 'hex'));
CREATE POLICY enrollment_token_redeem_update ON public.enrollment_token FOR UPDATE
    USING (token_hash = decode(NULLIF(current_setting('app.enrollment_token_hash', true), ''), 'hex'))
    WITH CHECK (token_hash = decode(NULLIF(current_setting('app.enrollment_token_hash', true), ''), 'hex'));

COMMIT;
