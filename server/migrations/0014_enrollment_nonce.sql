-- 0014_enrollment_nonce.sql — one-time enrollment nonces that bind a Keystore key's
-- attestation challenge to a token (ADR 0032 §2). A nonce is 32 random bytes, valid for
-- 10 minutes, single use, and tied to one token by its hash; RLS mirrors the token's narrow
-- hash policy so the runtime role can create/consume it without a tenant context.
BEGIN;
CREATE TABLE public.enrollment_nonce (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    token_id uuid NOT NULL,
    token_hash bytea NOT NULL CHECK (octet_length(token_hash) = 32),
    nonce_hash bytea NOT NULL CHECK (octet_length(nonce_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    UNIQUE (nonce_hash),
    FOREIGN KEY (tenant_id, token_id) REFERENCES public.enrollment_token(tenant_id, id) ON DELETE CASCADE,
    CHECK (expires_at > created_at),
    CHECK (used_at IS NULL OR used_at >= created_at)
);
CREATE INDEX enrollment_nonce_token_idx ON public.enrollment_nonce (tenant_id, token_id);

ALTER TABLE public.enrollment_nonce ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.enrollment_nonce FORCE ROW LEVEL SECURITY;
-- Creating a nonce happens with the token's own hash in the GUC, exactly like a token read.
CREATE POLICY enrollment_nonce_token_insert ON public.enrollment_nonce FOR INSERT
    WITH CHECK (token_hash = decode(NULLIF(current_setting('app.enrollment_token_hash', true), ''), 'hex'));
CREATE POLICY enrollment_nonce_token_select ON public.enrollment_nonce FOR SELECT
    USING (token_hash = decode(NULLIF(current_setting('app.enrollment_token_hash', true), ''), 'hex'));
-- Consuming one is keyed by its own hash so a caller must know the 256-bit nonce.
CREATE POLICY enrollment_nonce_lookup_select ON public.enrollment_nonce FOR SELECT
    USING (nonce_hash = decode(NULLIF(current_setting('app.enrollment_nonce_hash', true), ''), 'hex'));
CREATE POLICY enrollment_nonce_lookup_update ON public.enrollment_nonce FOR UPDATE
    USING (nonce_hash = decode(NULLIF(current_setting('app.enrollment_nonce_hash', true), ''), 'hex'))
    WITH CHECK (nonce_hash = decode(NULLIF(current_setting('app.enrollment_nonce_hash', true), ''), 'hex'));
COMMIT;