-- Runtime grants for Cendoryx License Server (Task 13).
-- Executed after migrations-central/*.sql by install-license-server.sh / setup-license-server.ps1.
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_license') THEN
    RAISE EXCEPTION 'role cendoryx_license must be created by installer with a generated secret password';
  END IF;
END
$$;

GRANT USAGE ON SCHEMA public TO cendoryx_license;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO cendoryx_license;
GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA public TO cendoryx_license;

-- Audit log is append-only for the runtime role: no updates, deletes, truncates, or sequence resets.
REVOKE UPDATE, DELETE, TRUNCATE ON TABLE license_audit_log FROM cendoryx_license;
GRANT SELECT, INSERT ON TABLE license_audit_log TO cendoryx_license;
REVOKE UPDATE ON SEQUENCE license_audit_log_id_seq FROM cendoryx_license;
GRANT USAGE, SELECT ON SEQUENCE license_audit_log_id_seq TO cendoryx_license;
