-- 0045_backup_history.sql — Installation backup run history (pilot plan Task 9).
-- Records both scheduled and manual backup attempts, their archive metadata (file name,
-- size, SHA-256) and sanitized failure messages so the dashboard can show backup health
-- and alert operators when a backup fails. Installation-wide (no tenant RLS).
BEGIN;

CREATE TABLE IF NOT EXISTS public.backup_run (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    trigger text NOT NULL CHECK (trigger IN ('scheduled', 'manual')),
    status text NOT NULL CHECK (status IN ('running', 'succeeded', 'failed')),
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    destination text NOT NULL DEFAULT '',
    file_name text NOT NULL DEFAULT '',
    size_bytes bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
    sha256 text NOT NULL DEFAULT '',
    error_message text NOT NULL DEFAULT '',
    triggered_by text NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_backup_run_started_at ON public.backup_run (started_at DESC);

COMMIT;
