-- Per-operator read mark for the License Server bell. Notifications themselves are derived
-- from current state; only "read up to when" is stored.
CREATE TABLE IF NOT EXISTS license_notification_read (
    operator_id uuid NOT NULL REFERENCES license_operator(id) ON DELETE CASCADE,
    group_key   text NOT NULL CHECK (length(group_key) BETWEEN 1 AND 160),
    read_up_to  timestamptz NOT NULL,
    PRIMARY KEY (operator_id, group_key)
);

-- Existing installs apply migrations without re-running the role script.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_license') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON license_notification_read TO cendoryx_license;
  END IF;
END
$$;
