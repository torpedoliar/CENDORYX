-- 0025_apk_release.sql — App Catalog (Fase 2): one row per uploaded APK. The bytes live on
-- disk under CENDORYX_APK_DIR, addressed by a server-generated stored_name (never a
-- client-supplied path); the row carries the SHA-256 the agent verifies before installing.
-- (tenant_id, package, version_code) is unique: the same build is not uploaded twice.
BEGIN;

CREATE TABLE public.apk_release (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    package text NOT NULL CHECK (length(btrim(package)) > 0),
    version_name text NOT NULL DEFAULT '' CHECK (length(version_name) <= 64),
    version_code bigint NOT NULL CHECK (version_code > 0),
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes bigint NOT NULL CHECK (size_bytes > 0),
    stored_name text NOT NULL CHECK (length(btrim(stored_name)) > 0),
    created_by_type text NOT NULL,
    created_by_identifier text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, package, version_code)
);
CREATE INDEX apk_release_tenant_created_idx ON public.apk_release (tenant_id, created_at DESC);

ALTER TABLE public.apk_release ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.apk_release FORCE ROW LEVEL SECURITY;
CREATE POLICY apk_release_tenant_isolation ON public.apk_release
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

COMMIT;
