-- Central console registration codes and registration audit trail (Item 258, Task 1).
-- Expand-only: additive tables and nullable/defaulted columns so N-1 License Server
-- binaries keep running against this schema.

CREATE TABLE IF NOT EXISTS license_registration_code (
    id uuid PRIMARY KEY,
    customer_id uuid NOT NULL REFERENCES license_customer(id) ON DELETE CASCADE,
    code_hash text NOT NULL UNIQUE,
    -- code_prefix is a display label derived from the public record id ("CDX-REG-" + first 8
    -- uuid characters); it is never a fragment of the one-time code itself.
    code_prefix text NOT NULL,
    label text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    used_by_installation_id uuid REFERENCES license_installation(id) ON DELETE SET NULL,
    revoked_at timestamptz,
    created_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS license_registration_code_customer_idx
    ON license_registration_code (customer_id, created_at DESC);
CREATE INDEX IF NOT EXISTS license_registration_code_expires_idx
    ON license_registration_code (expires_at);

ALTER TABLE license_installation
    ADD COLUMN IF NOT EXISTS last_registration_at timestamptz,
    ADD COLUMN IF NOT EXISTS last_registration_status text NOT NULL DEFAULT '';

-- Phase 2 metadata-only inventory: the allowlisted health report and the previous/current
-- snapshots are stored as jsonb so the N-1 binary, which never reads these columns, keeps
-- checking in and updating the installation exactly as before. Old check-ins carry no
-- health and therefore leave the snapshots (and the activity trail) untouched.
ALTER TABLE license_installation
    ADD COLUMN IF NOT EXISTS last_health_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS previous_snapshot jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS current_snapshot jsonb NOT NULL DEFAULT '{}'::jsonb;

CREATE TABLE IF NOT EXISTS license_installation_activity (
    id bigserial PRIMARY KEY,
    installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
    customer_id uuid NOT NULL REFERENCES license_customer(id) ON DELETE CASCADE,
    occurred_at timestamptz NOT NULL DEFAULT now(),
    kind text NOT NULL CHECK (kind IN ('registration', 'checkin_diff', 'license_sync', 'backup', 'upgrade', 'task')),
    summary text NOT NULL DEFAULT '',
    old_state jsonb NOT NULL DEFAULT '{}'::jsonb,
    new_state jsonb NOT NULL DEFAULT '{}'::jsonb,
    task_id uuid
);

CREATE INDEX IF NOT EXISTS license_installation_activity_inst_idx
    ON license_installation_activity (installation_id, occurred_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS license_installation_activity_cust_idx
    ON license_installation_activity (customer_id, occurred_at DESC, id DESC);

-- Phase 3 remote task queue (Task 8): a closed set of four official actions. Rows are the
-- operator's proposal; the installation polls and reports, and the MDM decides execution only
-- after its own admin approves. Additive and N-1 safe: nothing here is read by older binaries.
CREATE TABLE IF NOT EXISTS license_remote_task (
    id uuid PRIMARY KEY,
    installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
    customer_id uuid NOT NULL REFERENCES license_customer(id) ON DELETE CASCADE,
    action_type text NOT NULL CHECK (action_type IN ('refresh_status', 'sync_license', 'backup_local', 'upgrade_official')),
    params_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    requires_approval boolean NOT NULL DEFAULT true,
    status text NOT NULL CHECK (status IN (
        'pending_delivery', 'delivered', 'pending_customer_approval', 'approved',
        'executing', 'succeeded', 'failed', 'rejected', 'expired', 'cancelled',
        'manual_check_required', 'manual_recovery_required'
    )),
    proposed_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
    proposed_by_label text NOT NULL DEFAULT '',
    proposed_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    delivered_at timestamptz,
    -- Optional approved window in which the action may run; both sides are stored together.
    window_start timestamptz,
    window_end timestamptz,
    decided_by_label text NOT NULL DEFAULT '',
    decided_at timestamptz,
    started_at timestamptz,
    finished_at timestamptz,
    result_summary text NOT NULL DEFAULT '',
    result_meta jsonb NOT NULL DEFAULT '{}'::jsonb,
    error_message text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Server-internal reference to the license issued for an approved sync_license task.
-- Additive and nullable, so N-1 binaries (which never read it) keep working.
ALTER TABLE license_remote_task
    ADD COLUMN IF NOT EXISTS license_id uuid REFERENCES license_issued(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS license_remote_task_inst_idx
    ON license_remote_task (installation_id, proposed_at DESC);
CREATE INDEX IF NOT EXISTS license_remote_task_poll_idx
    ON license_remote_task (installation_id, status, expires_at);
