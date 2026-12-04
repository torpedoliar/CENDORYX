-- P5: Device group move, retire-on-wipe flag, kiosk pause timestamp, and resume_kiosk command.
BEGIN;

ALTER TABLE public.device
    ADD COLUMN IF NOT EXISTS kiosk_paused_until timestamptz,
    ADD COLUMN IF NOT EXISTS retire_on_wipe boolean NOT NULL DEFAULT false;

ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_type_check;
ALTER TABLE public.command ADD CONSTRAINT command_type_check
    CHECK (command_type IN (
        'lock', 'reboot', 'ring', 'message', 'wipe',
        'reset_password', 'install_app', 'uninstall_app', 'clear_app_data', 'push_file',
        'remote_session', 'resume_kiosk'
    ));

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app') THEN
        GRANT UPDATE (kiosk_paused_until, retire_on_wipe) ON public.device TO cendoryx_app;
    END IF;
END $$;

COMMIT;
