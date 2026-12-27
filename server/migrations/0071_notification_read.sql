-- Read state of the dashboard bell: one row per admin and group (type, or type:site), not
-- per handset. Reading is personal; it is not an acknowledgement and is not audited.
CREATE TABLE IF NOT EXISTS public.notification_read (
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    admin_user_id uuid NOT NULL,
    group_key text NOT NULL CHECK (length(group_key) BETWEEN 1 AND 160),
    read_up_to timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, admin_user_id, group_key),
    FOREIGN KEY (tenant_id, admin_user_id) REFERENCES public.admin_user(tenant_id, id) ON DELETE CASCADE
);

ALTER TABLE public.notification_read ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.notification_read FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS notification_read_tenant_isolation ON public.notification_read;
CREATE POLICY notification_read_tenant_isolation ON public.notification_read
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app') THEN
        GRANT SELECT, INSERT, UPDATE ON public.notification_read TO cendoryx_app;
    END IF;
END $$;
