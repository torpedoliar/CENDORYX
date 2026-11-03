-- 0015_doorbell_events.sql — doorbell signaling + the agent outbox event pipeline
-- (ADR 0031 doorbell, agent-v1 §5/§8, ADR 0044).
--
-- What this adds:
--   * command.signal_seq: a globally monotonic number stamped on every command so the
--     doorbell cursor can answer "is there a command newer than the cursor?" with one
--     indexed lookup. A global sequence satisfies the per-device question (any newer
--     command for this device), and avoids per-device counter contention.
--   * device_event: the server-side landing table for the agent's outbox (agent-v1 §8).
--     MVP kinds are policy_applied and agent_lifecycle; shift/custody kinds join when
--     Shift Mode lands and reuse the same UNIQUE (tenant_id, device_id, client_event_id)
--     replay guard that makes uploads idempotent.
--
-- NOTIFY is sent from the store code inside the same transaction as the change it
-- signals (pg_notify is transactional), so nothing is written here for it.
BEGIN;
CREATE SEQUENCE public.command_signal_seq;

ALTER TABLE public.command
    ADD COLUMN signal_seq bigint NOT NULL DEFAULT nextval('public.command_signal_seq');

CREATE INDEX command_signal_idx ON public.command (tenant_id, device_id, signal_seq DESC);

CREATE TABLE public.device_event (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE RESTRICT,
    device_id uuid NOT NULL,
    -- Client-generated at event time, never reused: replays answer DUPLICATE instead of
    -- double-storing (agent-v1 §8).
    client_event_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('policy_applied', 'agent_lifecycle')),
    -- Monotonic per device, enforced against device.event_seq in the upload transaction.
    sequence bigint NOT NULL CHECK (sequence >= 0),
    payload jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
    occurred_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, device_id, client_event_id),
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device(tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX device_event_device_idx ON public.device_event (tenant_id, device_id, sequence);

ALTER TABLE public.device_event ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.device_event FORCE ROW LEVEL SECURITY;
-- Same tenant GUC discipline as every other product table: the runtime role can only ever
-- touch rows of the tenant that was verified before the transaction (RLS FORCE, fail-closed).
CREATE POLICY device_event_tenant_isolation ON public.device_event
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

-- Where the highest uploaded sequence per device lives; the upload transaction bumps it
-- only when every event in the batch was stored in order.
ALTER TABLE public.device
    ADD COLUMN event_seq bigint NOT NULL DEFAULT 0;

-- Privileges: follow the least-privilege pattern (INSERT/SELECT only on the event table;
-- no UPDATE/DELETE — device_event is append-only like the audit log). The sequence feeds
-- command inserts through its column default, so the runtime role needs USAGE only.
GRANT USAGE ON SEQUENCE public.command_signal_seq TO cendoryx_app;
GRANT SELECT, INSERT ON public.device_event TO cendoryx_app;
GRANT UPDATE (event_seq) ON public.device TO cendoryx_app;
COMMIT;
