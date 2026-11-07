-- Optional two-factor authentication (ADR 0051). TOTP becomes opt-in per administrator:
-- a NULL totp_secret means sign-in stops after the password, and the account owner can
-- enroll TOTP later from the dashboard or be recovered through the offline CLI.
ALTER TABLE admin_user ALTER COLUMN totp_secret DROP NOT NULL;