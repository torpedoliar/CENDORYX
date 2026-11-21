-- license (0028) and tenant_settings (0033) declared FORCE ROW LEVEL SECURITY and a tenant
-- policy but never ENABLE ROW LEVEL SECURITY, and FORCE alone does nothing: every tenant's
-- license and alert recipients were readable by the runtime role regardless of app.tenant_id.
-- Every access already runs inside a tenant transaction, so enabling RLS changes no result.
--
-- The policies are recreated in the tolerant shape the other tables use: a pooled
-- connection whose app.tenant_id was set locally earlier reads '' afterwards, and
-- ''::uuid would raise an error instead of matching nothing.
DROP POLICY IF EXISTS license_tenant_isolation ON license;
CREATE POLICY license_tenant_isolation ON license
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
ALTER TABLE license ENABLE ROW LEVEL SECURITY;
ALTER TABLE license FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_settings_tenant_isolation ON tenant_settings;
CREATE POLICY tenant_settings_tenant_isolation ON tenant_settings
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
ALTER TABLE tenant_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_settings FORCE ROW LEVEL SECURITY;
