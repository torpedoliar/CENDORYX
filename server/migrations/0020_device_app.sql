-- 0020_device_app.sql — the installed-application inventory the agent reports
-- (roadmap Fase 1 "Inventaris perangkat & aplikasi"). One row per package per device; a
-- report REPLACES the device's list atomically, so a removed app disappears. The data is a
-- snapshot, not history: the audit trail lives elsewhere and an app list is not evidence.
BEGIN;
CREATE TABLE public.device_app (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    device_id uuid NOT NULL,
    package_name text NOT NULL
        CHECK (length(package_name) BETWEEN 1 AND 200 AND package_name !~ '\s'),
    version_name text CHECK (version_name IS NULL OR length(version_name) <= 100),
    version_code bigint CHECK (version_code IS NULL OR version_code >= 0),
    is_system boolean NOT NULL DEFAULT false,
    reported_at timestamptz NOT NULL,
    UNIQUE (tenant_id, device_id, package_name),
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device(tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX device_app_device_idx ON public.device_app (tenant_id, device_id, package_name);

ALTER TABLE public.device_app ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.device_app FORCE ROW LEVEL SECURITY;
-- Standard tenant isolation, identical to every other product table (RLS FORCE, GUC tenant).
CREATE POLICY device_app_tenant_isolation ON public.device_app
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
COMMIT;
