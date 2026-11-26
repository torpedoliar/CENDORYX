BEGIN;
ALTER TABLE public.command DROP CONSTRAINT command_lifecycle_check;
ALTER TABLE public.command ADD CONSTRAINT command_lifecycle_check CHECK (CASE status
    WHEN 'queued' THEN sent_at IS NULL AND acknowledged_at IS NULL AND finished_at IS NULL AND cancelled_at IS NULL
    WHEN 'sent' THEN sent_at IS NOT NULL AND acknowledged_at IS NULL AND finished_at IS NULL AND cancelled_at IS NULL
    WHEN 'acknowledged' THEN sent_at IS NOT NULL AND acknowledged_at IS NOT NULL AND finished_at IS NULL AND cancelled_at IS NULL
    WHEN 'succeeded' THEN sent_at IS NOT NULL AND finished_at IS NOT NULL AND cancelled_at IS NULL
    WHEN 'failed' THEN sent_at IS NOT NULL AND finished_at IS NOT NULL AND cancelled_at IS NULL
    WHEN 'cancelled' THEN cancelled_at IS NOT NULL AND finished_at IS NULL AND (acknowledged_at IS NULL OR sent_at IS NOT NULL)
    WHEN 'expired' THEN finished_at IS NOT NULL AND cancelled_at IS NULL
    ELSE false END);
COMMIT;
