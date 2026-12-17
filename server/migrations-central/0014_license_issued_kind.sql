-- License kind marker kept outside the signed payload: '' = regular, 'trial' = one-time
-- 1-month trial (enforced in IssueLicense). Expand-only; existing rows default to ''.
ALTER TABLE license_issued
    ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT '';
