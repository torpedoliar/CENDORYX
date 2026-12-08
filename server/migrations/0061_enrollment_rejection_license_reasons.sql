-- 0061_enrollment_rejection_license_reasons.sql — expand-only addition of license
-- enforcement rejection reason codes (PR-A1b) for operator-visible enrollment refusals.
BEGIN;

ALTER TABLE public.enrollment_rejection
    DROP CONSTRAINT IF EXISTS enrollment_rejection_reason_code_check;

ALTER TABLE public.enrollment_rejection
    ADD CONSTRAINT enrollment_rejection_reason_code_check CHECK (reason_code IN (
        'token_expired', 'token_revoked', 'token_exhausted', 'group_not_found',
        'seat_limit_reached', 'license_expired', 'license_revoked',
        'license_required', 'license_invalid',
        'device_already_enrolled', 'device_serial_conflict',
        'device_site_mismatch', 'device_credential_in_use'
    ));

COMMIT;
