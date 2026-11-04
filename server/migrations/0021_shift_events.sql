-- 0021_shift_events.sql — Shift Mode event kinds (ADR 0009, agent-v1 §8). The event
-- pipeline of 0015 shipped with policy_applied/agent_lifecycle only; the outbox now also
-- carries the custody events the contract already describes:
--   * shift_login  {operator: <employee_id>}     -> opens a shift_session for the device
--   * shift_logout {session_client_event_id}     -> closes it
-- The unique index (tenant_id, device_id, client_event_id) of shift_session keeps offline
-- replay idempotent, and the partial unique indexes of 0001 stay the last fence for
-- "one operator = one device".
BEGIN;
ALTER TABLE public.device_event DROP CONSTRAINT device_event_kind_check;
ALTER TABLE public.device_event ADD CONSTRAINT device_event_kind_check
    CHECK (kind IN ('policy_applied', 'agent_lifecycle', 'shift_login', 'shift_logout'));

COMMIT;
