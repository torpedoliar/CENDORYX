-- License Server self-update history (pilot plan Task 16).
-- Expand-only: adds a new table so N-1 License Server binaries keep running untouched.

CREATE TABLE IF NOT EXISTS license_update_run (
    id uuid PRIMARY KEY,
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

CREATE INDEX IF NOT EXISTS license_update_run_started_idx ON license_update_run (started_at DESC);
