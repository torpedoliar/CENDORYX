-- 0064_update_run_migration_evidence.sql — Migration/restore evidence on update runs
-- (Item 258, Task 14). Expand-only: two defaulted columns, so N-1 binaries that never read
-- them keep inserting and updating update_run unchanged.
--
-- A central upgrade task left 'executing' by a restart is resolved from its update_run row.
-- Whether migrations ran (or the database was restored during a rollback) decides between a
-- plain failure and manual_recovery_required: once the schema moved ahead, an automatic MSI
-- downgrade is not safe and a human must follow the restore runbook.

BEGIN;

ALTER TABLE public.update_run
    ADD COLUMN IF NOT EXISTS migrations_applied boolean NOT NULL DEFAULT false;

ALTER TABLE public.update_run
    ADD COLUMN IF NOT EXISTS db_restored boolean NOT NULL DEFAULT false;

COMMIT;
