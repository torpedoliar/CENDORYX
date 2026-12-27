-- A device authenticates before its tenant is known, so the lookup filters on secret_hash
-- alone. UNIQUE (tenant_id, secret_hash) cannot serve that: every request read every row.
CREATE INDEX IF NOT EXISTS device_credential_secret_hash_idx ON public.device_credential (secret_hash);
