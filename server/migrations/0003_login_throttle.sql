-- Sign-in throttling (ADR 0020). Apply once, transactionally, as the migration owner.
--
-- This table deliberately has no row-level security, for the same reason as
-- admin_user and admin_session: a sign-in attempt is resolved before any tenant
-- context exists. It also has no foreign key to admin_user, which is what makes an
-- unknown address throttle exactly like a real one, so a 429 cannot be used to
-- discover which addresses exist.
--
-- "key" is SHA-256 of the lowercased address. Storing only the digest means the
-- table cannot be read as a roster of who tried to sign in.
BEGIN;

CREATE TABLE public.login_throttle (
    key bytea PRIMARY KEY CHECK (octet_length(key) = 32),
    failures integer NOT NULL CHECK (failures > 0),
    first_failure_at timestamptz NOT NULL,
    last_failure_at timestamptz NOT NULL,
    -- NULL means "no lock recorded"; a past value means "lock expired".
    locked_until timestamptz,
    CHECK (last_failure_at >= first_failure_at)
);
-- Serves the housekeeping sweep that drops rows nobody has touched for a day.
CREATE INDEX login_throttle_stale_idx ON public.login_throttle (last_failure_at);

COMMIT;
