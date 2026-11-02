-- Alerts (ADR to be recorded in this change; matches proto AlertService).
--
-- The prototype contract (proto/cendoryx/v1/operations.proto) declared AlertService and its
-- messages, but migration 0001 never materialised the table. This adds it so the first
-- write operation — acknowledging an alert — has somewhere to land.
--
-- An alert is derived from device state by the backend, never written by the dashboard.
-- The dashboard may only move it open -> acknowledged (and later, resolved by the pipeline).
BEGIN;

CREATE TABLE public.alert (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    -- A tenant-wide alert (no device) is allowed; a device alert references that device.
    device_id uuid,
    type text NOT NULL CHECK (length(btrim(type)) > 0),
    severity text NOT NULL DEFAULT 'info' CHECK (severity IN ('info', 'warning', 'critical')),
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'acknowledged', 'resolved')),
    summary text NOT NULL CHECK (length(btrim(summary)) > 0),
    raised_at timestamptz NOT NULL DEFAULT now(),
    acknowledged_at timestamptz,
    resolved_at timestamptz,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device(tenant_id, id) ON DELETE CASCADE,
    -- open has no timestamps; acknowledged has acknowledged_at; resolved has both.
    CHECK (status = 'open' OR acknowledged_at IS NOT NULL),
    CHECK (status <> 'resolved' OR resolved_at IS NOT NULL),
    CHECK (status <> 'open' OR (acknowledged_at IS NULL AND resolved_at IS NULL))
);
CREATE INDEX alert_tenant_status_idx ON public.alert (tenant_id, status, raised_at DESC);

ALTER TABLE public.alert ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.alert FORCE ROW LEVEL SECURITY;
CREATE POLICY alert_tenant_isolation ON public.alert
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

COMMIT;
