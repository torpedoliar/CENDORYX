-- 0016_device_nonce.sql — one-time nonces that bind a RENEWED Keystore key's attestation
-- challenge to an already-enrolled device (ADR 0032 §2/§3, ADR 0044 follow-up). Mirrors the
-- enrollment nonce of migration 0014: 32 random bytes, 10 minutes, single use, narrow
-- hash-GUC RLS so the runtime role can consume a nonce only by knowing it.
BEGIN;
CREATE TABLE public.device_nonce (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    device_id uuid NOT NULL,
    nonce_hash bytea NOT NULL CHECK (octet_length(nonce_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    UNIQUE (nonce_hash),
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device(tenant_id, id) ON DELETE CASCADE,
    CHECK (expires_at > created_at),
    CHECK (used_at IS NULL OR used_at >= created_at)
);
CREATE INDEX device_nonce_device_idx ON public.device_nonce (tenant_id, device_id);

ALTER TABLE public.device_nonce ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.device_nonce FORCE ROW LEVEL SECURITY;
-- The server issues nonces with full tenant context; consuming one only needs its own hash.
CREATE POLICY device_nonce_tenant_insert ON public.device_nonce FOR INSERT
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY device_nonce_lookup_select ON public.device_nonce FOR SELECT
    USING (nonce_hash = decode(NULLIF(current_setting('app.device_nonce_hash', true), ''), 'hex'));
CREATE POLICY device_nonce_lookup_update ON public.device_nonce FOR UPDATE
    USING (nonce_hash = decode(NULLIF(current_setting('app.device_nonce_hash', true), ''), 'hex'))
    WITH CHECK (nonce_hash = decode(NULLIF(current_setting('app.device_nonce_hash', true), ''), 'hex'));
COMMIT;
