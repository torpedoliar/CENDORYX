-- Instance settings (pilot plan Task 1): operational configuration that used to live in
-- environment variables now lives here and is edited from the dashboard. One row per
-- setting key; the value is JSON. Secrets (SMTP password, bot token, later private keys)
-- are stored as {"sealed": "<base64 AES-256-GCM>"} under the installation master key, never
-- in plaintext. The table is installation-wide (not tenant-scoped), so it has no RLS: only
-- the settings service reads it, and writes notify every API process to reload.
CREATE TABLE IF NOT EXISTS instance_settings (
    key text PRIMARY KEY CHECK (key ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$' AND char_length(key) <= 100),
    value jsonb NOT NULL,
    updated_by text NOT NULL CHECK (length(btrim(updated_by)) > 0),
    updated_at timestamptz NOT NULL DEFAULT now()
);
