-- 0047_updater_and_agent_rollout.sql — Installation update run history (pilot plan Task 16).
-- Expand-only: adds a new installation-wide table so N-1 binaries keep running untouched.
BEGIN;

CREATE TABLE IF NOT EXISTS public.update_run (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    product text NOT NULL CHECK (product IN ('cendoryx', 'cendoryx-license-server')),
    from_version text NOT NULL DEFAULT '',
    to_version text NOT NULL DEFAULT '',
    trigger text NOT NULL CHECK (trigger IN ('manual', 'scheduled', 'upload')),
    status text NOT NULL CHECK (status IN ('running', 'succeeded', 'rolled_back', 'failed')),
    backup_path text NOT NULL DEFAULT '',
    rollback_reason text NOT NULL DEFAULT '',
    error_message text NOT NULL DEFAULT '',
    triggered_by text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);

CREATE INDEX IF NOT EXISTS idx_update_run_started_at ON public.update_run (started_at DESC);

COMMIT;
