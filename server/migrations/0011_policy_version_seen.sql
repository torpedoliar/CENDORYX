-- 0011_policy_version_seen.sql — record the latest published revision the agent fetched
-- and retained. This is a client report, not proof the platform enforced every rule (ADR 0038).
BEGIN;
ALTER TABLE public.device ADD COLUMN policy_version_seen bigint
    CHECK (policy_version_seen IS NULL OR policy_version_seen >= 0);
COMMIT;
