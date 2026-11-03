-- 0013_device_certificate.sql — metadata sertifikat klien perangkat (ADR 0043, ADR 0032 §3/§7).
-- Reuse device_credential: kind 'mtls-cert' memakai secret_hash sebagai SHA-256 DER dari
-- sertifikat klien; kolom baru mencatat fakta terbit yang dibutuhkan audit/rekey. RLS dan
-- policy hash sempit dari 0008 tidak berubah, jadi lookup pra-tenant tetap jalur yang sama.
BEGIN;
ALTER TABLE public.device_credential
    ADD COLUMN serial_number_hex text,
    ADD COLUMN public_key_sha256 bytea
        CHECK (public_key_sha256 IS NULL OR octet_length(public_key_sha256) = 32),
    ADD COLUMN not_before timestamptz,
    ADD COLUMN not_after timestamptz,
    ADD COLUMN key_security_level text
        CHECK (key_security_level IN ('software', 'trusted_environment', 'strong_box')),
    ADD COLUMN attestation jsonb
        CHECK (attestation IS NULL OR jsonb_typeof(attestation) = 'object'),
    ADD CONSTRAINT device_credential_cert_times
        CHECK (not_before IS NULL OR not_after IS NULL OR not_after >= not_before);
COMMIT;