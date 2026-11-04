-- 0022_custody_indexes.sql — The live custody-history endpoint (ADR 0046) pages keyset by
-- (started_at DESC, id DESC) across the whole tenant, but 0001 only indexed per-device and
-- per-operator history (shift_session_history_device/operator), so the unfiltered
-- newest-first page had no covering index. shift_session_history_tenant serves it; the
-- partial twin serves the ActiveOnly filter (ended_at IS NULL) without scanning closed
-- sessions. Read-only for the runtime role: index maintenance needs no new grant
-- (dev/app-role.sql stays least-privilege).
BEGIN;
CREATE INDEX shift_session_history_tenant
    ON public.shift_session (tenant_id, started_at DESC, id DESC);
CREATE INDEX shift_session_active_tenant
    ON public.shift_session (tenant_id, started_at DESC, id DESC)
    WHERE ended_at IS NULL;
COMMIT;
