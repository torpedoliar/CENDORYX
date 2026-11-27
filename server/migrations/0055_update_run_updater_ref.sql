-- 0055_update_run_updater_ref.sql — Track updater run reference, notification state, and rollback trigger.
-- Expand-only: existing N-1 binaries keep running untouched.
BEGIN;

ALTER TABLE public.update_run
    ADD COLUMN IF NOT EXISTS updater_run_id text NOT NULL DEFAULT '';

ALTER TABLE public.update_run
    ADD COLUMN IF NOT EXISTS notified_at timestamptz;

ALTER TABLE public.update_run
    DROP CONSTRAINT IF EXISTS update_run_trigger_check;

ALTER TABLE public.update_run
    ADD CONSTRAINT update_run_trigger_check
    CHECK (trigger IN ('manual', 'scheduled', 'upload', 'rollback'));

COMMIT;
