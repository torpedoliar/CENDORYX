-- 0018_event_watermark_sentinel.sql — an event sequence of 0 is VALID (the agent's first
-- event derives its number from the queue: -1 initial, so 0 is the first). The watermark
-- must therefore start BELOW zero, otherwise the very first upload is refused as
-- out_of_order forever. Migration 0015 shipped the column with DEFAULT 0, which did exactly
-- that; audit 2026-11-04 caught it.
BEGIN;
ALTER TABLE public.device
    ALTER COLUMN event_seq SET DEFAULT -1;

-- Devices that never accepted an event still carry the old default. Rows with 0 and no
-- stored events can only be "nothing accepted yet": move them to the sentinel. (A device
-- that DID accept an event has event_seq equal to that event's sequence, and every accepted
-- sequence is >= 0, so this UPDATE cannot touch a real watermark.)
UPDATE public.device d
   SET event_seq = -1
 WHERE d.event_seq = 0
   AND NOT EXISTS (SELECT 1 FROM public.device_event e WHERE e.device_id = d.id);
COMMIT;
