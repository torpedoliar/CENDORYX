-- 0023_shift_session_snapshot.sql — Custody history is a record of who held the device at
-- the time, not of who the operator is today: a rename or employee-id change must never
-- rewrite the past (ADR 0009). The session snapshots operator_employee_id and operator_name
-- at open time; reads use the snapshot and stop joining operator. Backfill fills both from
-- the operator row, then the NOT NULL constraints are set (every session has an operator by
-- FK, so nothing can stay NULL). Write-once at INSERT by the runtime role; no new grant.
BEGIN;
ALTER TABLE public.shift_session ADD COLUMN operator_employee_id text;
ALTER TABLE public.shift_session ADD COLUMN operator_name text;
UPDATE public.shift_session s
   SET operator_employee_id = o.employee_id,
       operator_name = o.name
  FROM public.operator o
 WHERE o.id = s.operator_id
   AND s.operator_employee_id IS NULL;
ALTER TABLE public.shift_session ALTER COLUMN operator_employee_id SET NOT NULL;
ALTER TABLE public.shift_session ALTER COLUMN operator_name SET NOT NULL;
COMMIT;
