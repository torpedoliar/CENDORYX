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
-- Authentication tables are not tenant-RLS protected (see migrations/0002_admin_auth.sql).
GRANT SELECT, INSERT, UPDATE ON public.admin_user TO cendoryx_app;
-- DELETE is limited to expired/revoked sessions (housekeeping on sign-in).
GRANT SELECT, INSERT, UPDATE, DELETE ON public.admin_session TO cendoryx_app;
-- Sign-in throttling (migrations/0003_login_throttle.sql): read and rewrite one row
-- per attempt. DELETE removes the row on a successful sign-in and on the stale sweep.
GRANT SELECT, INSERT, UPDATE, DELETE ON public.login_throttle TO cendoryx_app;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM PUBLIC;
