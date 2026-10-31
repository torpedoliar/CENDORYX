-- One rule for admin identity (ADR 0021). Apply once, transactionally.
--
-- Login normalises the address in Go (auth.NormalizeEmail) and compares it exactly, and
-- the throttle key derives from that same value. This constraint makes the rule
-- enforceable: a stored address is already lowercase ASCII, so the database can never
-- fold it differently from Go and split one account into two throttle keys.
--
-- The pattern is a sanity check, not full RFC 5322: it rejects internationalised
-- addresses, which Fase 0 does not support (docs/open-questions.md). A row that
-- violates it makes this migration fail loudly instead of silently becoming
-- unreachable at sign-in.
BEGIN;

ALTER TABLE public.admin_user
    ADD CONSTRAINT admin_user_email_normalised CHECK (
        email = lower(email)
        AND email ~ $$^[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}$$
    );

-- The old unique index folded case in SQL; with normalised rows the address itself is
-- the key, so the index no longer needs an expression.
DROP INDEX public.admin_user_email_unique;
CREATE UNIQUE INDEX admin_user_email_unique ON public.admin_user (email);

COMMIT;
