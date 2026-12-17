-- Phase 1 license delivery: the issued_at of the license the MDM reports as installed in its
-- signed check-in (expand-only, nullable). NULL = never reported (legacy MDM or none yet).
ALTER TABLE license_installation
    ADD COLUMN IF NOT EXISTS installed_issued_at timestamptz;
