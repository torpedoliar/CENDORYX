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
-- Sites and groups are managed in the dashboard (pilot plan Task 6, org.manage). RLS scopes
-- every row to the session tenant; foreign keys (RESTRICT) refuse deleting a site or group
-- that devices, operators or enrollment tokens still point at. A group is created with its
-- policy (one per group), and a group without devices, tokens or policy history can be
-- deleted together with its empty policy.
GRANT INSERT (id, tenant_id, name, time_zone, latitude, longitude, radius_m) ON public.site TO cendoryx_app;
GRANT UPDATE (name, time_zone, latitude, longitude, radius_m) ON public.site TO cendoryx_app;
GRANT DELETE ON public.site TO cendoryx_app;
GRANT INSERT (id, tenant_id, site_id, name, device_mode) ON public.device_group TO cendoryx_app;
GRANT UPDATE (name, device_mode) ON public.device_group TO cendoryx_app;
GRANT DELETE ON public.device_group TO cendoryx_app;
GRANT INSERT (id, tenant_id, group_id, name) ON public.policy TO cendoryx_app;
GRANT DELETE ON public.policy TO cendoryx_app;
-- Alerts: the service reads and acknowledges them (migrations/0005_alert.sql). Column-level
-- UPDATE: a transition moves exactly the lifecycle columns (resolved_at reserved for the
-- resolve path); type, severity and summary are written once at INSERT time and are never
-- rewritten by the runtime role. The REVOKE keeps re-running this file convergent.
REVOKE UPDATE ON public.alert FROM cendoryx_app;
GRANT SELECT ON public.alert TO cendoryx_app;
GRANT UPDATE (status, acknowledged_at, resolved_at) ON public.alert TO cendoryx_app;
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
-- ADR 0051 self-service 2FA: the runtime role may flip only its own account's totp_secret
-- (the handler resolves the session's own admin id — never client input).
GRANT UPDATE (totp_secret) ON public.admin_user TO cendoryx_app;
-- Admin management in the dashboard (pilot plan Task 6): an owner creates admins, changes
-- role, name and active, and a one-time reset link sets a password. Column-level: the runtime
-- role can never set instance_admin (only the setup function does) nor move an admin to
-- another tenant, and there is no DELETE (deactivate instead; sessions cascade on delete).
GRANT INSERT (id, tenant_id, email, display_name, password_hash, totp_secret, role) ON public.admin_user TO cendoryx_app;
GRANT UPDATE (display_name, role, active, password_hash) ON public.admin_user TO cendoryx_app;
GRANT SELECT, INSERT ON public.admin_password_reset TO cendoryx_app;
GRANT UPDATE (used_at) ON public.admin_password_reset TO cendoryx_app;
-- DELETE is limited to expired/revoked sessions (housekeeping on sign-in).
GRANT SELECT, INSERT, UPDATE, DELETE ON public.admin_session TO cendoryx_app;
-- Sign-in throttling (migrations/0003_login_throttle.sql): read and rewrite one row
-- per attempt. DELETE removes the row on a successful sign-in and on the stale sweep.
GRANT SELECT, INSERT, UPDATE, DELETE ON public.login_throttle TO cendoryx_app;
-- Device commands (migrations/0006_device_command.sql, ADR 0028): dispatch inserts, cancel
-- updates queued -> cancelled. No DELETE: a command, like its audit row, is history.
GRANT SELECT, INSERT, UPDATE ON public.command TO cendoryx_app;
GRANT SELECT, INSERT, UPDATE ON public.pilot_reset_incident TO cendoryx_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON public.pilot_reset_review TO cendoryx_app;
-- Policies and enrollment tokens (migrations/0007_policy_publish_enrollment.sql, ADR 0029).
-- Column-level UPDATE: the API may move a policy's revision, edit or publish a draft, and
-- consume or revoke a token, nothing else. A published version is additionally frozen by a
-- trigger. No DELETE anywhere: history and issued tokens are never erased by the service.
-- Creating a policy row is not an API operation yet, so policy gets no INSERT.
GRANT SELECT ON public.policy, public.policy_version, public.enrollment_token TO cendoryx_app;
GRANT UPDATE (revision, updated_at) ON public.policy TO cendoryx_app;
GRANT INSERT ON public.policy_version TO cendoryx_app;
GRANT UPDATE (rules, state, published_at) ON public.policy_version TO cendoryx_app;
GRANT INSERT ON public.enrollment_token TO cendoryx_app;
GRANT UPDATE (uses_count, revoked_at) ON public.enrollment_token TO cendoryx_app;
-- Device enrollment (migrations/0008_device_enrollment.sql, ADR 0033): redeeming a token
-- creates the device, so the runtime role gains INSERT on device but still no UPDATE or
-- DELETE there; credentials are issued and revoked, never erased.
GRANT INSERT ON public.device TO cendoryx_app;
GRANT SELECT, INSERT ON public.device_credential TO cendoryx_app;
GRANT UPDATE (revoked_at) ON public.device_credential TO cendoryx_app;
-- License (migration 0028, ADR 0050): read-only for the runtime role — activation is the
-- CLI's job, so a compromised process cannot forge entitlement.
GRANT SELECT ON public.license TO cendoryx_app;
-- The agent loop (migrations/0009_agent_loop.sql, ADR 0034): a heartbeat may refresh exactly
-- telemetry columns (the policy version was added in migration 0011); a command claim moves
-- queued -> sent and an ack records the result.
-- No DELETE and no INSERT on command from this path: the agent only reports on work it was
-- given.
GRANT UPDATE (last_seen_at, battery_percent, storage_free_bytes, agent_version) ON public.device TO cendoryx_app;
-- Hardware refresh facts (migration 0026, roadmap Fase 1): heartbeat-only columns, nil-safe.
GRANT UPDATE (os_version, security_patch, battery_cycle_count, charging) ON public.device TO cendoryx_app;
-- Identity and network inventory (migration 0048, Task 19): heartbeat-only, nil-safe.
GRANT UPDATE (imei, meid, wifi_mac, wifi_ssid, ip_address, carrier, signal_dbm) ON public.device TO cendoryx_app;
-- Remote control readiness (migration 0052, Task 23): heartbeat-only, nil-safe.
GRANT UPDATE (control_available) ON public.device TO cendoryx_app;
-- Self-update comparison key (migration 0030, T8): heartbeat-only, nil-safe.
GRANT UPDATE (agent_version_code) ON public.device TO cendoryx_app;
-- Agent capability flags (migration 0057, Kiosk Stage 2): heartbeat-only, fail-closed overwrite.
GRANT UPDATE (agent_capabilities) ON public.device TO cendoryx_app;
-- Device SDK and ABI facts (migration 0058, Kiosk Stage 3): heartbeat-only.
GRANT UPDATE (sdk_int, supported_abis) ON public.device TO cendoryx_app;
GRANT UPDATE (policy_version_seen) ON public.device TO cendoryx_app;
-- Enrollment nonces (migration 0014, ADR 0032 §2): the agent creates and consumes them
-- under the same narrow hash policies as the token itself.
GRANT SELECT, INSERT, UPDATE ON public.enrollment_nonce TO cendoryx_app;
-- Policy enforcement report (migration 0012, ADR 0041): the agent may move exactly these
-- columns from a heartbeat; they are claims about what was enforced, never about compliance.
GRANT UPDATE (applied_policy_version, policy_apply_state, policy_apply_detail) ON public.device TO cendoryx_app;
-- Policy for the agent and command expiry (migrations/0010_agent_policy_expiry.sql, ADR 0036)
-- add no privilege: reading a published policy reuses SELECT on policy_version, expiring a
-- command reuses SELECT/UPDATE on command, and enumerating tenant ids is a row policy that
-- only opens under app.expiry_sweep = 'on' inside the sweeper's own transaction.
-- Doorbell + outbox events (migration 0015, ADR 0044): the runtime role stamps commands
-- with the signal sequence through its column default (USAGE only), appends outbox events
-- (append-only, INSERT/SELECT like the audit log) and advances exactly the device event
-- watermark column.
GRANT USAGE ON SEQUENCE public.command_signal_seq TO cendoryx_app;
GRANT SELECT, INSERT ON public.device_event TO cendoryx_app;
GRANT UPDATE (event_seq) ON public.device TO cendoryx_app;
-- Instance settings (migration 0040, pilot plan Task 1): the API reads and writes the
-- installation's own configuration. No DELETE: a cleared setting is an explicit empty value.
GRANT SELECT, INSERT, UPDATE ON public.instance_settings TO cendoryx_app;
-- First-run setup (migration 0043, pilot plan Task 5): the server stores the hash of the
-- one-time setup code it printed; completing setup goes through the SECURITY DEFINER
-- function, which refuses once an admin exists. The runtime role still cannot insert a
-- partner, tenant, site, group or admin directly.
GRANT SELECT ON public.setup_state TO cendoryx_app;
GRANT INSERT (singleton, code_hash, code_created_at) ON public.setup_state TO cendoryx_app;
GRANT UPDATE (code_hash, code_created_at) ON public.setup_state TO cendoryx_app;
GRANT EXECUTE ON FUNCTION public.cendoryx_complete_setup(bytea, text, text, text, text, text, text, text, text, text) TO cendoryx_app;
-- Device retirement (migration 0038): an admin retires a device, and a retired handset that
-- enrolls again is reactivated into the new token's group. Still no DELETE on device.
-- The site never changes: shift_session history is keyed by (site, device).
GRANT UPDATE (retired_at, enrolled_at, group_id, enrolled_via_token_id) ON public.device TO cendoryx_app;
-- P5 (migration 0060): kiosk pause window.
GRANT UPDATE (kiosk_paused_until) ON public.device TO cendoryx_app;
-- Two-stage release (migration 0069). Guarded: tests apply this file to older schemas.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'public.device'::regclass AND attname = 'released_at') THEN
        GRANT UPDATE (release_requested_at, released_at) ON public.device TO cendoryx_app;
    END IF;
END $$;
-- Device renewal nonces (migration 0016, ADR 0032 §2/§3): issued with tenant context,
-- consumed under the same narrow hash-GUC discipline as the enrollment nonce.
GRANT SELECT, INSERT, UPDATE ON public.device_nonce TO cendoryx_app;
-- Nonce cleanup (migration 0017): the sweeper deletes only EXPIRED nonces, and the
-- delete policies in the migration enforce that bound even if the query is wrong. Nonces
-- are operational secrets keyed by hash, not tenant rows, so the grant is not per-tenant.
GRANT DELETE ON public.enrollment_nonce, public.device_nonce TO cendoryx_app;
-- Event retention (migration 0019): the background sweeper deletes telemetry older than
-- the configured window. device_event stays otherwise append-only; only the sweeper issues
-- DELETE, and RLS still scopes every row to its tenant.
GRANT DELETE ON public.device_event TO cendoryx_app;
-- Application inventory (migration 0020): a report replaces the device's snapshot, so the
-- agent path inserts and deletes its own rows; the dashboard reads.
GRANT SELECT, INSERT, DELETE ON public.device_app TO cendoryx_app;
GRANT SELECT, INSERT, DELETE ON public.managed_config_schema TO cendoryx_app;
-- Shift custody (migration 0021): an unknown operator is rejected AND raises an alert
-- (ADR 0009), so the event pipeline needs INSERT on alert; acknowledging reuses UPDATE.
GRANT INSERT ON public.alert TO cendoryx_app;
-- Shift custody (migration 0021, ADR 0009): the pipeline resolves an employee id and
-- opens/closes shift sessions. Operators are read-only to the runtime (an admin manages
-- them), and the PIN verifier — a derived secret — is not even readable: the pipeline
-- matches employee ids, it never checks PINs. Sessions are history and are never deleted
-- by the service; closing moves exactly the end-of-session columns, never the facts
-- written at open time. The REVOKEs keep re-running this file convergent.
REVOKE SELECT ON public.operator FROM cendoryx_app;
GRANT SELECT (id, tenant_id, site_id, employee_id, name, department, active, preferred_language, created_at)
    ON public.operator TO cendoryx_app;
-- Operator CRUD (wave task 16A): the people.manage API creates, edits and removes
-- operators. Column-level: pin_verifier is not insertable or updatable through the runtime
-- role (it is derived out of band), employee_id is insert-once (a rename is
-- deactivate-and-create, keeping custody pairing legible), and created_at keeps its default.
GRANT INSERT (id, tenant_id, site_id, employee_id, name, department, preferred_language, active)
    ON public.operator TO cendoryx_app;
GRANT UPDATE (name, department, preferred_language, active) ON public.operator TO cendoryx_app;
GRANT DELETE ON public.operator TO cendoryx_app;
REVOKE UPDATE ON public.shift_session FROM cendoryx_app;
GRANT SELECT, INSERT ON public.shift_session TO cendoryx_app;
GRANT UPDATE (ended_at, close_reason) ON public.shift_session TO cendoryx_app;
-- App catalog (migration 0025, Fase 2; extended in 0058 for Kiosk Stage 3): the dashboard
-- uploads, lists and approves/revokes builds for kiosk; the agent downloads one. Rows stay
-- non-deletable, and apk_release_guard keeps identity/digest/populated metadata immutable.
REVOKE UPDATE ON public.apk_release FROM cendoryx_app;
GRANT SELECT, INSERT ON public.apk_release TO cendoryx_app;
GRANT UPDATE (
    min_sdk, target_sdk, supported_abis, signing_cert_sha256, signature_scheme, has_launcher_activity,
    approved_for_kiosk, approved_by_admin_id, approved_at
) ON public.apk_release TO cendoryx_app;
-- Alert notifications (migration 0024, ADR 0010): the event pipeline enqueues one row per
-- configured channel; the worker leases rows (status/attempts/locked_until/last_error/
-- sent_at) and the retention sweep deletes finished ones. Bodies carry the alert summary
-- only, never a credential.
GRANT SELECT, INSERT ON public.alert_notification TO cendoryx_app;
GRANT UPDATE (status, attempts, locked_until, last_error, sent_at) ON public.alert_notification TO cendoryx_app;
GRANT DELETE ON public.alert_notification TO cendoryx_app;
-- Tenant settings (migration 0033, T13): the owner reads and writes the operational row
-- through /v1/settings; updated_by/updated_at are written with every change. No DELETE —
-- dropping the row is not a dashboard operation (it would silently reset alerting).
GRANT SELECT ON public.tenant_settings TO cendoryx_app;
GRANT INSERT (tenant_id, offline_threshold_minutes, alert_email_to, alert_telegram_chat_id, updated_by, updated_at)
    ON public.tenant_settings TO cendoryx_app;
GRANT UPDATE (offline_threshold_minutes, alert_email_to, alert_telegram_chat_id, updated_by, updated_at)
    ON public.tenant_settings TO cendoryx_app;
-- Partner access keys (migration 0034): the runtime verifies a bearer by hash and reads the
-- partner row + its tenants under the app.partner_id GUC. No INSERT/UPDATE/DELETE — keys are
-- minted and revoked only by the privileged CLI (cendoryx-admin), never the HTTP surface.
GRANT SELECT ON public.partner_key TO cendoryx_app;
-- Instance backups (migration 0045, pilot plan Task 9): installation-wide backup history.
GRANT SELECT, INSERT, UPDATE, DELETE ON public.backup_run TO cendoryx_app;
-- Installation updates (migration 0047, pilot plan Task 16): update & rollback history.
GRANT SELECT, INSERT, UPDATE, DELETE ON public.update_run TO cendoryx_app;
-- Central remote task executions (migration 0062, Item 258 Task 9): the runtime persists a
-- task before executing it and reports its outcome; no DELETE (history is the recovery record).
GRANT SELECT, INSERT, UPDATE ON public.remote_task_execution TO cendoryx_app;
-- Remote view sessions (migration 0051, pilot plan Task 22): active & past session audit.
GRANT SELECT, INSERT, UPDATE ON public.remote_session TO cendoryx_app;
-- Installation license (migration 0046, ADR 0059, pilot plan Task 11): read-only for the
-- runtime role; activation runs under the migrator role via cendoryx-admin.
GRANT SELECT ON public.instance_license TO cendoryx_app;
-- Stacked license sets & reminder dedup (migrations 0067, 0068, ADR 0066): the MDM
-- lifecycle (running as cendoryx_app) persists verified sets/packages, records notice acks,
-- and tracks sent expiry/void reminders. Signature verification in ResolveEffectiveLicense
-- remains authoritative on every read.
GRANT SELECT, INSERT, UPDATE ON public.license_set TO cendoryx_app;
GRANT SELECT, INSERT, DELETE ON public.license_package TO cendoryx_app;
DO $$
BEGIN
    IF to_regclass('public.license_reminder_log') IS NOT NULL THEN
        EXECUTE 'GRANT SELECT, INSERT ON public.license_reminder_log TO cendoryx_app';
    END IF;
END $$;
GRANT EXECUTE ON FUNCTION public.license_legacy_package_id(text, text) TO cendoryx_app;
GRANT EXECUTE ON FUNCTION public.license_legacy_ts(text) TO cendoryx_app;
GRANT EXECUTE ON FUNCTION public.license_legacy_issued_text(text) TO cendoryx_app;
GRANT EXECUTE ON FUNCTION public.cendoryx_installation_device_count() TO cendoryx_app;
-- Enrollment rejections (migration 0059, P2): coalesced per-tenant refusal log with 30-day retention.
GRANT SELECT, INSERT, DELETE ON public.enrollment_rejection TO cendoryx_app;
GRANT UPDATE (last_seen_at, attempt_count) ON public.enrollment_rejection TO cendoryx_app;
-- Bell read state (migration 0071). Guarded: tests apply this file to older schemas.
DO $$
BEGIN
    IF to_regclass('public.notification_read') IS NOT NULL THEN
        GRANT SELECT, INSERT, UPDATE ON public.notification_read TO cendoryx_app;
    END IF;
END $$;
-- Update approvals (migration 0073). Guarded like the table above.
DO $$
BEGIN
    IF to_regclass('public.update_approval') IS NOT NULL THEN
        GRANT SELECT, INSERT, UPDATE ON public.update_approval TO cendoryx_app;
    END IF;
END $$;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM PUBLIC;
-- In-app backup role (created by the installers, ADR 0027). The dashboard updater runs
-- migrations without an installer, so new tables and sequences need their read grant here.
-- Read-only, and skipped where the role does not exist.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_backup') THEN
        GRANT USAGE ON SCHEMA public TO cendoryx_backup;
        GRANT SELECT ON ALL TABLES IN SCHEMA public TO cendoryx_backup;
        GRANT SELECT ON ALL SEQUENCES IN SCHEMA public TO cendoryx_backup;
        IF to_regnamespace('cendoryx_deploy') IS NOT NULL THEN
            GRANT USAGE ON SCHEMA cendoryx_deploy TO cendoryx_backup;
            GRANT SELECT ON ALL TABLES IN SCHEMA cendoryx_deploy TO cendoryx_backup;
            GRANT SELECT ON ALL SEQUENCES IN SCHEMA cendoryx_deploy TO cendoryx_backup;
        END IF;
    END IF;
END $$;
