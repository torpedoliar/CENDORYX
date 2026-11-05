-- 0024_alert_notification.sql — Alert delivery outbox (ADR 0010: alerts go to Email and
-- Telegram). Alerts are raised inside the event transaction; network delivery must never
-- happen there, so each alert enqueues one row per configured channel and a background
-- worker drains the queue with bounded retries. The row carries the destination captured
-- at enqueue time, so changing the configuration never rewrites what was already queued.
--
-- status: queued -> sending (lease) -> sent | failed (after max attempts);
-- an expired lease ('sending' with locked_until past) is reclaimed by the next sweep.
BEGIN;

CREATE TABLE public.alert_notification (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    alert_id uuid NOT NULL,
    channel text NOT NULL CHECK (channel IN ('email', 'telegram')),
    destination text NOT NULL CHECK (length(btrim(destination)) > 0),
    subject text NOT NULL,
    body text NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'sending', 'sent', 'failed')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    locked_until timestamptz,
    last_error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    sent_at timestamptz,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, alert_id) REFERENCES public.alert(tenant_id, id) ON DELETE CASCADE,
    CHECK (status <> 'sent' OR sent_at IS NOT NULL)
);
CREATE INDEX alert_notification_queue_idx ON public.alert_notification (tenant_id, status, created_at)
    WHERE status IN ('queued', 'sending');

ALTER TABLE public.alert_notification ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.alert_notification FORCE ROW LEVEL SECURITY;
CREATE POLICY alert_notification_tenant_isolation ON public.alert_notification
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

COMMIT;
