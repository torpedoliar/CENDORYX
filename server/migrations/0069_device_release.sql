-- Two-stage release: retiring keeps the handset's credential until it reports that the
-- restrictions are gone. release_requested_at marks a release in progress, released_at its
-- confirmation. Both stay NULL for devices retired before this migration.
ALTER TABLE device
    ADD COLUMN IF NOT EXISTS release_requested_at timestamptz,
    ADD COLUMN IF NOT EXISTS released_at timestamptz;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app') THEN
        GRANT UPDATE (release_requested_at, released_at) ON public.device TO cendoryx_app;
    END IF;
END $$;
