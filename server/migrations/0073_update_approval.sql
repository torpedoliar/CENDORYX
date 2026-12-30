-- Guided updates (0.6.0). One admin approval is one version and one attempt. Instance-wide
-- like update_run: no tenant_id. Only additions, so a 0.5.0 server keeps working.
CREATE TABLE IF NOT EXISTS public.update_approval (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    version text NOT NULL CHECK (length(version) BETWEEN 1 AND 64),
    source text NOT NULL CHECK (source IN ('server', 'file')),
    release_id text NOT NULL DEFAULT '',
    bundle_sha256 text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'scheduled'
        CHECK (status IN ('scheduled', 'starting', 'started', 'cancelled', 'missed', 'blocked')),
    start_at timestamptz NOT NULL,
    deadline_at timestamptz NOT NULL,
    timezone text NOT NULL,
    approved_by text NOT NULL CHECK (length(btrim(approved_by)) > 0),
    reason_code text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
-- Two admins pressing at once: the database keeps one.
CREATE UNIQUE INDEX IF NOT EXISTS update_approval_one_active ON public.update_approval ((true))
    WHERE status IN ('scheduled', 'starting');

ALTER TABLE public.update_run
    ADD COLUMN IF NOT EXISTS data_unchanged boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS recovered boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS reason_code text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS step text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS detail jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS report_sent_at timestamptz,
    ADD COLUMN IF NOT EXISTS report_attempts integer NOT NULL DEFAULT 0;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app') THEN
        GRANT SELECT, INSERT, UPDATE ON public.update_approval TO cendoryx_app;
    END IF;
END $$;
