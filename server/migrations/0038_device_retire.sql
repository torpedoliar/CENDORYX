-- Device retirement (go-live audit, Stage 2). Retiring keeps the device row so custody,
-- command and audit history still resolve, but takes the device out of the fleet: its
-- credentials are revoked, it stops counting against the license seats, it drops out of the
-- list, overview and condition alerts, and it can no longer receive commands.
--
-- A retired handset may enroll again with any valid token of the same tenant. The row is
-- reactivated (same device_key) and moves to the token's group, so the hardware keeps one
-- continuous history instead of a second, orphaned identity.
ALTER TABLE device ADD COLUMN IF NOT EXISTS retired_at timestamptz;

ALTER TABLE device DROP CONSTRAINT IF EXISTS device_retired_after_enrolled;
ALTER TABLE device ADD CONSTRAINT device_retired_after_enrolled
    CHECK (retired_at IS NULL OR retired_at >= enrolled_at);
