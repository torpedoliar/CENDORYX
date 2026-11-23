-- License Server setup wizard, encrypted recovery state, settings, and backup history (Task 13).

CREATE TABLE license_setup_state (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    code_hash bytea,
    code_created_at timestamptz,
    recovery_pack_downloaded_at timestamptz,
    completed_at timestamptz
);

INSERT INTO license_setup_state (singleton) VALUES (true) ON CONFLICT DO NOTHING;

CREATE TABLE license_server_settings (
    key text PRIMARY KEY,
    value jsonb NOT NULL,
    updated_by text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE license_backup_run (
    id uuid PRIMARY KEY,
    trigger text NOT NULL CHECK (trigger IN ('manual', 'scheduled')),
    status text NOT NULL CHECK (status IN ('running', 'succeeded', 'failed')),
    file_name text NOT NULL DEFAULT '',
    size_bytes bigint NOT NULL DEFAULT 0,
    sha256 text NOT NULL DEFAULT '',
    error_message text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL,
    finished_at timestamptz
);

CREATE INDEX license_backup_run_started_idx ON license_backup_run (started_at DESC);
