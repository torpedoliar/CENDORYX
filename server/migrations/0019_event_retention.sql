-- 0019_event_retention.sql — device_event is telemetry, not the audit log: it must not grow
-- forever. The background sweeper deletes rows older than the configured retention
-- (CENDORYX_EVENT_RETENTION_DAYS, default 90). Deletion runs per tenant under the ordinary
-- RLS tenant policy; the index keeps the sweep cheap. The DELETE grant for the runtime role
-- lives in dev/app-role.sql.
BEGIN;
CREATE INDEX device_event_retention_idx ON public.device_event (tenant_id, created_at);
COMMIT;
