-- 0008_device_enrollment.sql — completes enrollment: a redeemed token now creates the
-- device and its first credential in the same transaction (ADR 0033).
BEGIN;

-- The hardware identity the agent presents at enrollment. A serial number is optional and
-- may repeat across tenants; device_key is what makes re-enrollment of the same handset
-- recognisable, so a retried request cannot create a second device.
ALTER TABLE public.device ADD COLUMN device_key text;
ALTER TABLE public.device ADD COLUMN enrolled_via_token_id uuid;
ALTER TABLE public.device ADD CONSTRAINT device_key_shape
    CHECK (device_key IS NULL OR (length(device_key) BETWEEN 8 AND 200 AND device_key ~ '^[A-Za-z0-9:._-]+$'));
CREATE UNIQUE INDEX device_key_unique ON public.device (tenant_id, device_key) WHERE device_key IS NOT NULL;
CREATE INDEX device_enrolled_via_idx ON public.device (enrolled_via_token_id) WHERE enrolled_via_token_id IS NOT NULL;

-- One row per credential a device may present. kind exists so the certificate path of
-- ADR 0032 can land beside today's bearer secret without a second table: 'bearer' stores
-- SHA-256 of the raw secret, a future 'mtls-cert' stores the certificate fingerprint.
CREATE TABLE public.device_credential (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    device_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('bearer', 'mtls-cert')),
    secret_hash bytea NOT NULL CHECK (octet_length(secret_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, secret_hash),
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device(tenant_id, id) ON DELETE CASCADE,
    CHECK (expires_at > created_at),
    CHECK (revoked_at IS NULL OR revoked_at >= created_at)
);
CREATE INDEX device_credential_device_idx ON public.device_credential (tenant_id, device_id);

ALTER TABLE public.device_credential ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.device_credential FORCE ROW LEVEL SECURITY;
CREATE POLICY device_credential_tenant_isolation ON public.device_credential
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

-- A device authenticates before any tenant context exists, so the lookup needs its own
-- narrow policy: holding app.device_credential_hash exposes exactly the matching row.
-- Same shape as the enrollment token policy in 0007; nothing else becomes visible.
CREATE POLICY device_credential_hash_lookup ON public.device_credential FOR SELECT
    USING (secret_hash = decode(NULLIF(current_setting('app.device_credential_hash', true), ''), 'hex'));

-- Exactly one live credential per device, so a retried enrollment rotates rather than
-- accumulating keys that nobody remembers to revoke.
CREATE UNIQUE INDEX device_credential_one_live ON public.device_credential (tenant_id, device_id)
    WHERE revoked_at IS NULL;

COMMIT;