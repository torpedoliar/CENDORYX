-- 0009_agent_loop.sql — the agent can now report presence and pull its work (ADR 0034).
BEGIN;

-- Facts a heartbeat refreshes. Nothing here is authoritative for billing or compliance;
-- it is what the dashboard shows next to a device.
ALTER TABLE public.device ADD COLUMN battery_percent smallint
    CHECK (battery_percent IS NULL OR battery_percent BETWEEN 0 AND 100);
ALTER TABLE public.device ADD COLUMN storage_free_bytes bigint
    CHECK (storage_free_bytes IS NULL OR storage_free_bytes >= 0);
ALTER TABLE public.device ADD COLUMN agent_version text
    CHECK (agent_version IS NULL OR length(btrim(agent_version)) > 0);

-- Claiming a command is an UPDATE guarded by SKIP LOCKED; the partial index from 0001
-- already covers the queued rows, this one serves the per-device claim order.
CREATE INDEX command_device_queue_idx ON public.command (tenant_id, device_id, created_at)
    WHERE status = 'queued';

COMMIT;