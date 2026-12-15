-- 0062_central_remote_tasks.sql — MDM-side persistence for central console tasks
-- (Item 258, Phase 3 / Task 9). Expand-only: one new table, no changes to existing ones.
--
-- The row is written before any execution, so a crash or a replayed poll can never run an
-- action twice. It is installation-scoped (single-tenant MDM database): no tenant column,
-- like backup_run and update_run.

BEGIN;

CREATE TABLE IF NOT EXISTS public.remote_task_execution (
    task_id uuid PRIMARY KEY,
    installation_id uuid NOT NULL,
    action_type text NOT NULL CHECK (action_type IN ('refresh_status', 'sync_license', 'backup_local', 'upgrade_official')),
    params_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    status text NOT NULL CHECK (status IN (
        'pending_delivery', 'delivered', 'pending_customer_approval', 'approved',
        'executing', 'succeeded', 'failed', 'rejected', 'expired', 'cancelled',
        'manual_check_required', 'manual_recovery_required'
    )),
    approval_mode text NOT NULL DEFAULT '',
    approved_by text NOT NULL DEFAULT '',
    approved_at timestamptz,
    expires_at timestamptz NOT NULL,
    window_start timestamptz,
    window_end timestamptz,
    started_at timestamptz,
    finished_at timestamptz,
    updater_run_id text NOT NULL DEFAULT '',
    result_summary text NOT NULL DEFAULT '',
    result_meta jsonb NOT NULL DEFAULT '{}'::jsonb,
    error_message text NOT NULL DEFAULT '',
    reported_to_central_at timestamptz,
    -- Delivery bookkeeping for the terminal-outcome report: the last failure and a bounded
    -- attempt counter, so a broken report is visible and never retried forever.
    report_error text NOT NULL DEFAULT '',
    report_attempts integer NOT NULL DEFAULT 0 CHECK (report_attempts >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS remote_task_execution_status_idx
    ON public.remote_task_execution (status, expires_at);
CREATE INDEX IF NOT EXISTS remote_task_execution_inst_idx
    ON public.remote_task_execution (installation_id, created_at DESC);

COMMIT;
