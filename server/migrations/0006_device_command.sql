-- Device commands (ADR 0028). Extends the command table from migration 0001; it does not
-- re-create it, so the original RLS policy command_tenant_isolation and the idempotency
-- unique key (tenant_id, device_id, idempotency_key) stay exactly as they were.
--
-- What this adds:
--   * the MVP command types (lock, reboot, message, wipe) as a CHECK;
--   * a payload shape per type (message carries 1..500 characters of text; the others
--     carry an empty object — the wipe confirmation is checked by the server, not stored);
--   * the full lifecycle: queued -> sent -> acknowledged -> succeeded | failed, plus
--     cancelled (only from queued) and expired, with CHECKs that tie each status to
--     exactly the timestamps it implies;
--   * expires_at and the creating actor (created_by_*), both NOT NULL;
--   * an index for the per-device history, newest first.
--
-- Delivery to the agent (queued -> sent and onwards) is NOT implemented here; see ADR 0028.
BEGIN;

ALTER TABLE public.command
    ADD COLUMN expires_at timestamptz,
    ADD COLUMN cancelled_at timestamptz,
    ADD COLUMN failure_reason text,
    ADD COLUMN created_by_type text,
    ADD COLUMN created_by_identifier text,
    -- Immutable admin id when the actor is an admin; an email can change, this cannot.
    ADD COLUMN created_by_admin_id uuid;

-- Rows written before this migration (none are expected) get a deterministic backfill so
-- the NOT NULL constraints below can be applied without guessing.
UPDATE public.command
   SET expires_at = created_at + interval '24 hours'
 WHERE expires_at IS NULL;
UPDATE public.command
   SET created_by_type = 'system', created_by_identifier = 'migration-0006'
 WHERE created_by_type IS NULL;

ALTER TABLE public.command
    ALTER COLUMN expires_at SET NOT NULL,
    ALTER COLUMN created_by_type SET NOT NULL,
    ALTER COLUMN created_by_identifier SET NOT NULL;

-- 0001 only allowed finished_at on succeeded/failed; the per-status checks below replace it.
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_check;
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_status_check;
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_command_type_check;

ALTER TABLE public.command
    ADD CONSTRAINT command_type_check
        CHECK (command_type IN ('lock', 'reboot', 'message', 'wipe')),
    ADD CONSTRAINT command_status_check
        CHECK (status IN ('queued', 'sent', 'acknowledged', 'succeeded', 'failed', 'cancelled', 'expired')),
    ADD CONSTRAINT command_idempotency_key_length
        CHECK (length(idempotency_key) <= 128),
    ADD CONSTRAINT command_created_by_check
        CHECK (length(btrim(created_by_type)) > 0 AND length(btrim(created_by_identifier)) > 0),
    ADD CONSTRAINT command_expiry_check
        CHECK (expires_at > created_at),
    -- message needs visible text of at most 500 characters; every other type has no payload.
    -- COALESCE matters: a missing text makes the expression NULL, and a CHECK passes on NULL.
    ADD CONSTRAINT command_payload_shape_check
        CHECK (COALESCE(CASE command_type
                 WHEN 'message' THEN jsonb_typeof(payload -> 'text') = 'string'
                                 AND length(btrim(payload ->> 'text')) > 0
                                 AND char_length(payload ->> 'text') <= 500
                                 AND payload - 'text' = '{}'::jsonb
                 ELSE payload = '{}'::jsonb
               END, false)),
    -- Each status implies exactly its timestamps. cancelled is only reachable from queued,
    -- so a cancelled row was never sent. expired and the two outcomes are terminal and
    -- carry finished_at.
    ADD CONSTRAINT command_lifecycle_check
        CHECK (CASE status
                 WHEN 'queued' THEN sent_at IS NULL AND acknowledged_at IS NULL
                                AND finished_at IS NULL AND cancelled_at IS NULL
                 WHEN 'sent' THEN sent_at IS NOT NULL AND acknowledged_at IS NULL
                              AND finished_at IS NULL AND cancelled_at IS NULL
                 WHEN 'acknowledged' THEN sent_at IS NOT NULL AND acknowledged_at IS NOT NULL
                                      AND finished_at IS NULL AND cancelled_at IS NULL
                 WHEN 'succeeded' THEN sent_at IS NOT NULL AND finished_at IS NOT NULL
                                   AND cancelled_at IS NULL
                 WHEN 'failed' THEN sent_at IS NOT NULL AND finished_at IS NOT NULL
                                AND cancelled_at IS NULL
                 WHEN 'cancelled' THEN cancelled_at IS NOT NULL AND sent_at IS NULL
                                   AND acknowledged_at IS NULL AND finished_at IS NULL
                 WHEN 'expired' THEN finished_at IS NOT NULL AND cancelled_at IS NULL
                 ELSE false
               END),
    ADD CONSTRAINT command_timestamp_order_check
        CHECK ((sent_at IS NULL OR sent_at >= created_at)
           AND (acknowledged_at IS NULL OR acknowledged_at >= sent_at)
           AND (finished_at IS NULL OR finished_at >= created_at)
           AND (cancelled_at IS NULL OR cancelled_at >= created_at)),
    ADD CONSTRAINT command_failure_reason_check
        CHECK (failure_reason IS NULL OR (status = 'failed' AND length(btrim(failure_reason)) > 0));

-- Per-device history, newest first (GET /v1/devices/{id}/commands).
CREATE INDEX command_device_history_idx
    ON public.command (tenant_id, device_id, created_at DESC, id DESC);

COMMIT;
