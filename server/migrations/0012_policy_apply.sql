-- 0012_policy_apply.sql — record what the agent actually enforced, not only what it
-- received (ADR 0041). All three columns are client reports; applied_policy_version may
-- only be sent once every rule of that version reached a terminal per-rule state, so it
-- is evidence of a completed apply attempt, never of compliance itself.
--   applied_policy_version — the version whose apply completed (applied or partial)
--   policy_apply_state     — progress of the newest seen version: pending|applied|partial
--   policy_apply_detail    — per-rule outcomes {"rules":[{"rule","state","reason"}]}
BEGIN;
ALTER TABLE public.device
    ADD COLUMN applied_policy_version bigint
        CHECK (applied_policy_version IS NULL OR applied_policy_version >= 0),
    ADD COLUMN policy_apply_state text
        CHECK (policy_apply_state IN ('pending', 'applied', 'partial')),
    ADD COLUMN policy_apply_detail jsonb
        CHECK (policy_apply_detail IS NULL OR jsonb_typeof(policy_apply_detail) = 'object');
COMMIT;
