-- P5: Device group move, retire-on-wipe payload, kiosk pause timestamp, and resume_kiosk command.
BEGIN;

ALTER TABLE public.device
    ADD COLUMN IF NOT EXISTS kiosk_paused_until timestamptz;

ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_type_check;
ALTER TABLE public.command ADD CONSTRAINT command_type_check
    CHECK (command_type IN (
        'lock', 'reboot', 'ring', 'message', 'wipe',
        'reset_password', 'install_app', 'uninstall_app', 'clear_app_data', 'push_file',
        'remote_session', 'resume_kiosk'
    ));

ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_payload_shape_check;
ALTER TABLE public.command ADD CONSTRAINT command_payload_shape_check CHECK (COALESCE(
    CASE command_type
        WHEN 'message'::text THEN ((jsonb_typeof((payload -> 'text'::text)) = 'string'::text) AND (length(btrim((payload ->> 'text'::text))) > 0) AND (char_length((payload ->> 'text'::text)) <= 500) AND ((payload - 'text'::text) = '{}'::jsonb))
        WHEN 'wipe'::text THEN (
            payload = '{}'::jsonb
            OR payload = '{"retire_on_wipe":true}'::jsonb
        )
        WHEN 'reset_password'::text THEN (
            payload = '{}'::jsonb
            OR (
                (payload - 'password'::text) = '{}'::jsonb
                AND jsonb_typeof(payload -> 'password'::text) = 'string'::text
                AND char_length(payload ->> 'password'::text) BETWEEN 4 AND 64
            )
        )
        WHEN 'install_app'::text THEN (
            (payload - 'release_id'::text - 'package'::text - 'version_code'::text - 'sha256'::text - 'size_bytes'::text - 'url'::text) = '{}'::jsonb
            AND (jsonb_typeof((payload -> 'version_code'::text)) = 'number'::text)
            AND ((payload ->> 'version_code'::text)::bigint > 0)
            AND (char_length(btrim((payload ->> 'package'::text))) BETWEEN 1 AND 200)
            AND ((payload ->> 'sha256'::text) ~ '^[0-9a-f]{64}$')
            AND ((payload ->> 'size_bytes'::text)::bigint > 0)
            AND (char_length(btrim((payload ->> 'release_id'::text))) = 36)
            AND (char_length(btrim((payload ->> 'url'::text))) BETWEEN 1 AND 300)
        )
        WHEN 'uninstall_app'::text THEN (
            ((payload - 'package'::text) = '{}'::jsonb)
            AND (char_length(btrim((payload ->> 'package'::text))) BETWEEN 1 AND 200)
        )
        WHEN 'clear_app_data'::text THEN (
            ((payload - 'package'::text) = '{}'::jsonb)
            AND (char_length(btrim((payload ->> 'package'::text))) BETWEEN 1 AND 200)
            AND (lower(btrim((payload ->> 'package'::text))) <> 'id.cendoryx.agent'::text)
        )
        WHEN 'push_file'::text THEN (
            ((payload - 'name'::text) - 'sha256'::text - 'size_bytes'::text - 'url'::text) = '{}'::jsonb
            AND (char_length(btrim((payload ->> 'name'::text))) BETWEEN 1 AND 200)
            AND ((payload ->> 'sha256'::text) ~ '^[0-9a-f]{64}$')
            AND ((payload ->> 'size_bytes'::text)::bigint > 0)
            AND (char_length(btrim((payload ->> 'url'::text))) BETWEEN 1 AND 300)
            AND ((payload ->> 'url'::text) ~ '^/v1/agent/files/[0-9a-f]{64}$')
        )
        WHEN 'remote_session'::text THEN (
            ((payload - 'session_id'::text - 'max_idle_seconds'::text) = '{}'::jsonb)
            AND (char_length(btrim((payload ->> 'session_id'::text))) = 36)
            AND (jsonb_typeof((payload -> 'max_idle_seconds'::text)) = 'number'::text)
            AND ((payload ->> 'max_idle_seconds'::text)::bigint BETWEEN 30 AND 1800)
        )
        ELSE (payload = '{}'::jsonb)
    END, false));

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app') THEN
        GRANT UPDATE (kiosk_paused_until) ON public.device TO cendoryx_app;
    END IF;
END $$;

COMMIT;
