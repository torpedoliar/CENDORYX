CREATE TABLE public.managed_config_schema (
    tenant_id uuid NOT NULL,
    device_id uuid NOT NULL,
    package_name text NOT NULL CHECK (length(package_name) BETWEEN 1 AND 200),
    schema_revision text NOT NULL CHECK (schema_revision ~ '^[0-9a-f]{64}$'),
    fields jsonb NOT NULL CHECK (jsonb_typeof(fields) = 'array'),
    PRIMARY KEY (tenant_id, device_id, package_name),
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device (tenant_id, id) ON DELETE CASCADE
);
ALTER TABLE public.managed_config_schema ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.managed_config_schema FORCE ROW LEVEL SECURITY;
CREATE POLICY managed_config_schema_tenant ON public.managed_config_schema
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
