-- Per-tenant operational settings (T13). One row per tenant, written by the owner through
-- /v1/settings. Every field is optional: a missing row (or a NULL column) means "use the
-- deployment default", never a silent zero. Alert destinations are recipients only — the
-- SMTP/Telegram transport credentials stay deployment configuration (env), so a tenant can
-- point alerts at its own inbox without ever seeing the relay's credentials.
CREATE TABLE tenant_settings (
    tenant_id uuid PRIMARY KEY REFERENCES tenant(id) ON DELETE CASCADE,
    -- How long a device may stay unseen before it counts as offline. Bounded so a typo
    -- cannot silence alerting (1440 = one day) or turn it into a per-minute drumbeat.
    offline_threshold_minutes integer CHECK (offline_threshold_minutes BETWEEN 5 AND 1440),
    alert_email_to text CHECK (alert_email_to IS NULL OR length(alert_email_to) BETWEEN 3 AND 320),
    alert_telegram_chat_id text CHECK (alert_telegram_chat_id IS NULL OR (length(alert_telegram_chat_id) BETWEEN 1 AND 64 AND alert_telegram_chat_id !~ '\s')),
    updated_by text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE tenant_settings FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_settings_tenant_isolation ON tenant_settings
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- The runtime role reads and writes the settings; DELETE stays with the owner via SQL (a
-- tenant dropping its row is not an operation the dashboard offers). Grants live in
-- dev/app-role.sql because a fresh database applies migrations before the role exists.
