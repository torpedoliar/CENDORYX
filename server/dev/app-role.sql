-- Dev-only runtime role. Apply AFTER the schema migration, as a superuser:
--   docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx < dev/app-role.sql
-- Production uses the same least-privilege shape, with a secret-managed password and
-- grants limited to the tables the service actually reads or writes.
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app') THEN
    CREATE ROLE cendoryx_app LOGIN PASSWORD 'local-development-only'
      NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT;
  END IF;
END
$$;

GRANT USAGE ON SCHEMA public TO cendoryx_app;
GRANT SELECT ON public.partner, public.tenant, public.site, public.device_group, public.device TO cendoryx_app;
-- Alerts: the service reads and acknowledges them (migrations/0005_alert.sql).
GRANT SELECT, UPDATE ON public.alert TO cendoryx_app;
-- Audit is append-only: the runtime role may insert and read (RLS scopes the read to the
-- session tenant) but can never alter or delete a past event. Reading was withheld until the
-- dashboard endpoint existed; ADR 0026 records the change.
GRANT SELECT, INSERT ON public.audit_event TO cendoryx_app;
-- Authentication tables are not tenant-RLS protected (see migrations/0002_admin_auth.sql).
-- The service only reads credentials. Creating or editing an admin is a privileged task
-- (cmd/seed today, an audited invitation path later), so the runtime role gets no write
-- grant here; the REVOKE keeps re-running this file convergent.
REVOKE INSERT, UPDATE, DELETE ON public.admin_user FROM cendoryx_app;
GRANT SELECT ON public.admin_user TO cendoryx_app;
-- DELETE is limited to expired/revoked sessions (housekeeping on sign-in).
GRANT SELECT, INSERT, UPDATE, DELETE ON public.admin_session TO cendoryx_app;
-- Sign-in throttling (migrations/0003_login_throttle.sql): read and rewrite one row
-- per attempt. DELETE removes the row on a successful sign-in and on the stale sweep.
GRANT SELECT, INSERT, UPDATE, DELETE ON public.login_throttle TO cendoryx_app;
-- Device commands (migrations/0006_device_command.sql, ADR 0028): dispatch inserts, cancel
-- updates queued -> cancelled. No DELETE: a command, like its audit row, is history.
GRANT SELECT, INSERT, UPDATE ON public.command TO cendoryx_app;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM PUBLIC;
