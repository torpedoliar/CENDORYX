-- 0007_central_security_hardening.sql (expand-only)
-- Adds TOTP step watermark for anti-replay and an active-owners index for atomic last-owner checks.
ALTER TABLE license_operator
    ADD COLUMN IF NOT EXISTS totp_last_step bigint;

CREATE INDEX IF NOT EXISTS license_operator_active_owners_idx
    ON license_operator (role, active)
    WHERE role = 'owner' AND active = true;
