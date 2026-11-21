-- Pilot plan Task 6: sites, groups and admins are managed in the dashboard, so the runtime
-- role gains exactly the writes that needs (grants live in dev/app-role.sql). This file adds
-- the one-time password reset links an owner hands out.
--
-- A reset token is 256 random bits; only its SHA-256 is stored. It is single use, expires,
-- and is useless once the admin is deactivated. Setting the new password revokes every live
-- session of that admin.
CREATE TABLE IF NOT EXISTS admin_password_reset (
    token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
    admin_user_id uuid NOT NULL REFERENCES admin_user (id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL REFERENCES tenant (id),
    created_by text NOT NULL CHECK (length(btrim(created_by)) > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    CHECK (expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS admin_password_reset_admin ON admin_password_reset (admin_user_id, created_at DESC);
