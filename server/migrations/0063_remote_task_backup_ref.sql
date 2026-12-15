-- 0063_remote_task_backup_ref.sql — Pre-upgrade backup reference for central upgrade tasks
-- (Item 258, Task 14). Expand-only: one nullable/defaulted column, so N-1 binaries that never
-- read it keep running unchanged.
--
-- When a central upgrade ends in an ambiguous or failed state, the local admin needs the
-- restore point the updater took before touching anything. Only the basename of the dump is
-- kept: the directory stays in the updater's own data dir and is never copied here.

BEGIN;

ALTER TABLE public.remote_task_execution
    ADD COLUMN IF NOT EXISTS backup_ref text NOT NULL DEFAULT '';

COMMIT;
