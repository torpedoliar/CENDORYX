-- MDM #225: first-run "skip 2FA for now" (expand-only, idempotent).
-- Additive nullable-free flag on license_operator; DEFAULT false keeps every existing row
-- unenrolled-without-skip (fail closed) and keeps N-1 binaries scanning cleanly, since the
-- column is simply never read/written there. The flag is written only by CompleteSetup for
-- the very first owner on a fresh install (same transaction as the operator insert), and
-- cleared in the same UPDATE/transaction that stores a non-empty TOTP secret (enroll/rotate)
-- and in the recovery reset, so a stored skip can never outlive an enrolled factor.

ALTER TABLE license_operator
    ADD COLUMN IF NOT EXISTS totp_deferred boolean NOT NULL DEFAULT false;
