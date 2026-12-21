-- ADR 0066 Fase C: MDM package expiry/void/v2-grace-forfeiture reminder deduplication
-- and runtime privileges for the stacked-license operational lifecycle.

CREATE TABLE IF NOT EXISTS license_reminder_log (
    package_id uuid NOT NULL,
    threshold text NOT NULL CHECK (threshold IN ('60d', '30d', '14d', '7d', '1d', 'expired', 'voided', 'trial_superseded')),
    ref text NOT NULL CHECK (length(btrim(ref)) > 0),
    alert_kind text NOT NULL DEFAULT '',
    sent_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (package_id, threshold, ref)
);

CREATE INDEX IF NOT EXISTS license_reminder_log_sent_idx ON license_reminder_log (sent_at DESC);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app') THEN
        GRANT SELECT, INSERT, UPDATE ON public.license_set TO cendoryx_app;
        GRANT SELECT, INSERT, DELETE ON public.license_package TO cendoryx_app;
        GRANT SELECT, INSERT ON public.license_reminder_log TO cendoryx_app;
    END IF;
END
$$;
