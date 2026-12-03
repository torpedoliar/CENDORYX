-- 0058_kiosk_prereq_releases.sql — Kiosk Stage 3: pre-kiosk prerequisite releases
-- approved from the tenant APK catalog, APK compatibility metadata, and device ABIs.
BEGIN;

ALTER TABLE public.apk_release
    ADD COLUMN min_sdk integer CHECK (min_sdk IS NULL OR min_sdk BETWEEN 1 AND 100),
    ADD COLUMN target_sdk integer CHECK (target_sdk IS NULL OR target_sdk BETWEEN 1 AND 100),
    ADD COLUMN supported_abis text[] NOT NULL DEFAULT '{}' CHECK (
        cardinality(supported_abis) <= 16 AND array_position(supported_abis, NULL::text) IS NULL
    ),
    ADD COLUMN signing_cert_sha256 text CHECK (
        signing_cert_sha256 IS NULL OR signing_cert_sha256 ~ '^[0-9a-f]{64}$'
    ),
    ADD COLUMN signature_scheme smallint CHECK (
        signature_scheme IS NULL OR signature_scheme IN (2, 3)
    ),
    ADD COLUMN has_launcher_activity boolean,
    ADD COLUMN approved_for_kiosk boolean NOT NULL DEFAULT false,
    ADD COLUMN approved_by_admin_id uuid REFERENCES public.admin_user(id) ON DELETE SET NULL,
    ADD COLUMN approved_at timestamptz;

CREATE INDEX apk_release_kiosk_approved_idx
    ON public.apk_release (tenant_id, package, version_code DESC)
    WHERE approved_for_kiosk = true;

-- Preserve immutability of apk_release rows while allowing:
--   1. Kiosk approval state flips (approved_for_kiosk, approved_by_admin_id, approved_at).
--   2. One-time metadata backfill on legacy pre-0058 rows where signing_cert_sha256 is NULL.
CREATE FUNCTION public.apk_release_guard() RETURNS trigger
    LANGUAGE plpgsql SET search_path = pg_catalog, public AS $$
BEGIN
    IF NEW.id <> OLD.id OR NEW.tenant_id <> OLD.tenant_id OR NEW.package <> OLD.package
       OR NEW.version_name <> OLD.version_name OR NEW.version_code <> OLD.version_code
       OR NEW.sha256 <> OLD.sha256 OR NEW.size_bytes <> OLD.size_bytes
       OR NEW.stored_name <> OLD.stored_name OR NEW.channel <> OLD.channel
       OR NEW.created_by_type <> OLD.created_by_type
       OR NEW.created_by_identifier <> OLD.created_by_identifier
       OR NEW.created_at <> OLD.created_at THEN
        RAISE EXCEPTION 'apk_release identity and digest columns are immutable'
            USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.signing_cert_sha256 IS NOT NULL OR OLD.has_launcher_activity IS NOT NULL THEN
        IF NEW.min_sdk IS DISTINCT FROM OLD.min_sdk
           OR NEW.target_sdk IS DISTINCT FROM OLD.target_sdk
           OR NEW.supported_abis IS DISTINCT FROM OLD.supported_abis
           OR NEW.signing_cert_sha256 IS DISTINCT FROM OLD.signing_cert_sha256
           OR NEW.signature_scheme IS DISTINCT FROM OLD.signature_scheme
           OR NEW.has_launcher_activity IS DISTINCT FROM OLD.has_launcher_activity THEN
            RAISE EXCEPTION 'apk_release compatibility metadata is immutable once populated'
                USING ERRCODE = 'check_violation';
        END IF;
    END IF;
    RETURN NEW;
END
$$;

CREATE TRIGGER apk_release_guard BEFORE UPDATE ON public.apk_release
    FOR EACH ROW EXECUTE FUNCTION public.apk_release_guard();

ALTER TABLE public.device
    ADD COLUMN supported_abis text[] NOT NULL DEFAULT '{}' CHECK (
        cardinality(supported_abis) <= 16 AND array_position(supported_abis, NULL::text) IS NULL
    );

COMMIT;
