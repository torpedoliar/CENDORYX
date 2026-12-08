-- 0009_update_run_correlation.sql (expand-only)
-- Correlates license_update_run rows with cendoryx-updater run IDs across restarts.
-- Safe to apply before 0008_authority_rotation_states.sql (A5): all central migration
-- runners track applied filenames individually in cendoryx_deploy.applied_migration, and
-- 0009 only alters license_update_run while 0008 alters license_authority_key.
ALTER TABLE license_update_run
    ADD COLUMN IF NOT EXISTS updater_run_id text NOT NULL DEFAULT '';
