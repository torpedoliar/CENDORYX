-- Pilot plan Task 5: first-run setup from the dashboard.
--
-- A fresh installation has no admin. The server then generates a one-time setup code,
-- stores only its SHA-256 here, prints the code in its log and in <data dir>/setup-code.txt,
-- and answers "setup required" everywhere except /v1/setup. The wizard proves the code and
-- calls cendoryx_complete_setup(), which creates the organization, first site, first group
-- and the first admin in one transaction and closes setup for good.
--
-- The runtime role cannot create partners, tenants, sites, groups or admins (app-role.sql),
-- and that stays true. The function is SECURITY DEFINER, owned by the migrating role, and
-- refuses to run once any admin exists or with a wrong code: the narrow door is the
-- function, not a grant.

CREATE TABLE IF NOT EXISTS setup_state (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    code_hash bytea CHECK (code_hash IS NULL OR length(code_hash) = 32),
    code_created_at timestamptz,
    completed_at timestamptz,
    completed_by text
);

-- An installation that already has an admin is set up.
INSERT INTO setup_state (singleton, completed_at, completed_by)
SELECT true, now(), 'migration:existing-admin'
 WHERE EXISTS (SELECT 1 FROM admin_user)
ON CONFLICT (singleton) DO NOTHING;

-- Partner and tenant rows are only ever inserted by the privileged bootstrap path. With
-- FORCE ROW LEVEL SECURITY a non-superuser owner needs an INSERT policy; it opens only for
-- the setup function's own transaction.
DROP POLICY IF EXISTS partner_insert_setup ON partner;
CREATE POLICY partner_insert_setup ON partner FOR INSERT
    WITH CHECK (current_setting('app.setup_mode', true) = 'on');
DROP POLICY IF EXISTS tenant_insert_setup ON tenant;
CREATE POLICY tenant_insert_setup ON tenant FOR INSERT
    WITH CHECK (current_setting('app.setup_mode', true) = 'on');

CREATE OR REPLACE FUNCTION cendoryx_complete_setup(
    p_code_hash bytea,
    p_organization text,
    p_site_name text,
    p_time_zone text,
    p_group_name text,
    p_device_mode text,
    p_admin_email text,
    p_admin_name text,
    p_password_hash text,
    p_totp_secret text
) RETURNS TABLE (tenant_id uuid, site_id uuid, group_id uuid, admin_id uuid)
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
DECLARE
    st setup_state%ROWTYPE;
    v_partner uuid := gen_random_uuid();
    v_tenant uuid := gen_random_uuid();
    v_site uuid := gen_random_uuid();
    v_group uuid := gen_random_uuid();
    v_policy uuid := gen_random_uuid();
    v_admin uuid := gen_random_uuid();
    v_actor text := 'setup-wizard:' || p_admin_email;
BEGIN
    SELECT * INTO st FROM setup_state WHERE singleton FOR UPDATE;
    IF NOT FOUND OR st.completed_at IS NOT NULL OR EXISTS (SELECT 1 FROM admin_user) THEN
        RAISE EXCEPTION 'setup is already complete' USING ERRCODE = 'CX001';
    END IF;
    IF st.code_hash IS NULL OR p_code_hash IS NULL OR st.code_hash <> p_code_hash THEN
        RAISE EXCEPTION 'setup code is not valid' USING ERRCODE = 'CX002';
    END IF;

    PERFORM set_config('app.setup_mode', 'on', true);
    PERFORM set_config('app.tenant_id', v_tenant::text, true);

    INSERT INTO partner (id, name) VALUES (v_partner, p_organization);
    INSERT INTO tenant (id, partner_id, name) VALUES (v_tenant, v_partner, p_organization);
    INSERT INTO site (id, tenant_id, name, time_zone) VALUES (v_site, v_tenant, p_site_name, p_time_zone);
    INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
        VALUES (v_group, v_tenant, v_site, p_group_name, p_device_mode);
    INSERT INTO policy (id, tenant_id, group_id, name) VALUES (v_policy, v_tenant, v_group, p_group_name || ' policy');
    INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role, instance_admin)
        VALUES (v_admin, v_tenant, p_admin_email, p_admin_name, p_password_hash, NULLIF(p_totp_secret, ''), 'owner', true);

    INSERT INTO audit_event (id, tenant_id, actor_type, actor_identifier, action, details)
    VALUES
        (gen_random_uuid(), v_tenant, 'setup', v_actor, 'tenant.create',
            jsonb_build_object('name', p_organization, 'partner_id', v_partner)),
        (gen_random_uuid(), v_tenant, 'setup', v_actor, 'site.create',
            jsonb_build_object('site_id', v_site, 'name', p_site_name, 'time_zone', p_time_zone)),
        (gen_random_uuid(), v_tenant, 'setup', v_actor, 'group.create',
            jsonb_build_object('group_id', v_group, 'site_id', v_site, 'name', p_group_name, 'device_mode', p_device_mode, 'policy_id', v_policy)),
        (gen_random_uuid(), v_tenant, 'setup', v_actor, 'admin.create',
            jsonb_build_object('admin_id', v_admin, 'email', p_admin_email, 'role', 'owner', 'instance_admin', true,
                'two_factor', p_totp_secret IS NOT NULL AND p_totp_secret <> ''));

    -- Placeholder installation identity (pilot plan Task 10 owns the real one).
    INSERT INTO instance_settings (key, value, updated_by)
    VALUES ('instance.id', to_jsonb(gen_random_uuid()::text), v_actor)
    ON CONFLICT (key) DO NOTHING;

    UPDATE setup_state SET code_hash = NULL, completed_at = now(), completed_by = v_actor WHERE singleton;

    RETURN QUERY SELECT v_tenant, v_site, v_group, v_admin;
END;
$$;

REVOKE ALL ON FUNCTION cendoryx_complete_setup(bytea, text, text, text, text, text, text, text, text, text) FROM PUBLIC;
