-- The provider's help contact per customer, and the update reports MDM servers send.
ALTER TABLE license_customer
    ADD COLUMN IF NOT EXISTS support_name  text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS support_phone text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS license_update_report (
    installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
    report_id       text NOT NULL CHECK (length(report_id) BETWEEN 1 AND 64),
    received_at     timestamptz NOT NULL,
    report          jsonb NOT NULL,
    PRIMARY KEY (installation_id, report_id)
);

CREATE INDEX IF NOT EXISTS license_update_report_received
    ON license_update_report (installation_id, received_at DESC, report_id COLLATE "C" DESC);

-- Existing installs apply migrations without re-running the role script.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_license') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON license_update_report TO cendoryx_license;
  END IF;
END
$$;
