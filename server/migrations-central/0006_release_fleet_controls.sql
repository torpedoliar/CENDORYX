-- Release fleet controls: channel promotion, yank kill-switch, installation pinning, and update heartbeat status.
-- Expand-only: nullable/defaulted columns so N-1 binaries keep scanning cleanly.

ALTER TABLE license_release
    ADD COLUMN IF NOT EXISTS published_channel text CHECK (published_channel IN ('pilot', 'stable')),
    ADD COLUMN IF NOT EXISTS yanked_at timestamptz,
    ADD COLUMN IF NOT EXISTS yanked_reason text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS yanked_by text NOT NULL DEFAULT '';

ALTER TABLE license_installation
    ADD COLUMN IF NOT EXISTS pinned_version text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_update_status text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_update_version text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_update_at timestamptz;
