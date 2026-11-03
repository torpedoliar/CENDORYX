-- 0017_nonce_cleanup.sql — let the background sweeper drop nonces that can no longer be
-- used. Single-use attestation nonces (0014 enrollment, 0016 device) are operational
-- secrets keyed by hash, not tenant data, so their cleanup is deliberately NOT tenant
-- scoped; the DELETE policies below still bound every delete to rows that have expired,
-- so even a buggy query cannot erase a live nonce. Grants live in dev/app-role.sql.
BEGIN;
-- Enrollment nonces (0014) carry token_hash and are invisible without the hash GUC; add a
-- delete policy for expired rows only.
CREATE POLICY enrollment_nonce_expired_delete ON public.enrollment_nonce FOR DELETE
    USING (expires_at < now());

-- Device renewal nonces (0016), same rule.
CREATE POLICY device_nonce_expired_delete ON public.device_nonce FOR DELETE
    USING (expires_at < now());

-- A DELETE still reads the rows it evaluates, and RLS applies the SELECT policies to that
-- read: without a select policy the expired rows are invisible and the delete silently
-- matches nothing (found by the 2026-11-04 audit). This policy exposes EXACTLY the expired
-- rows — never a live nonce hash — which also lets an operator inspect the cleanup backlog.
CREATE POLICY enrollment_nonce_expired_select ON public.enrollment_nonce FOR SELECT
    USING (expires_at < now());
CREATE POLICY device_nonce_expired_select ON public.device_nonce FOR SELECT
    USING (expires_at < now());

-- The sweeper reads nothing else and deletes only expired rows; a plain index keeps the
-- scan cheap on a long-lived instance.
CREATE INDEX enrollment_nonce_expiry_idx ON public.enrollment_nonce (expires_at);
CREATE INDEX device_nonce_expiry_idx ON public.device_nonce (expires_at);
COMMIT;
