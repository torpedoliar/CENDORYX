-- 0010_agent_policy_expiry.sql — the agent reads the policy that applies to its group, and
-- a sweeper retires commands that were never delivered (ADR 0036).
--
-- 1. The policy endpoint needs no new column or grant: policy and policy_version already
--    carry the tenant RLS policies, and a group has at most one policy
--    (UNIQUE (tenant_id, group_id) in 0001).
-- 2. Expiry needs two things:
--    * a partial index for "due commands of this tenant", so the sweeper does not scan the
--      whole command history once per tenant per minute;
--    * a way to enumerate tenants. RLS is FORCE'd on every table and the runtime role is
--      NOBYPASSRLS, so one UPDATE across tenants matches nothing. The sweeper therefore
--      works per tenant and needs the list of tenant ids; that is the only cross-tenant
--      read in the product, and it is gated by a GUC the server sets only inside the
--      sweeper's own transaction. Like every app.* GUC it is caller-settable (see the
--      header of 0001): the policy exposes tenant ids and nothing else, and the trusted
--      API is what keeps the scope narrow.
BEGIN;

CREATE INDEX command_expiry_idx ON public.command (tenant_id, expires_at)
    WHERE status IN ('queued', 'sent');

CREATE POLICY tenant_select_expiry_sweep ON public.tenant FOR SELECT
    USING (current_setting('app.expiry_sweep', true) = 'on');

COMMIT;
