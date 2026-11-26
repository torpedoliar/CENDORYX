-- Task 22: Remote View — remote_session table + remote_session command constraint.
ALTER TABLE command DROP CONSTRAINT IF EXISTS command_type_check;
ALTER TABLE command ADD CONSTRAINT command_type_check
    CHECK (command_type IN (
        'lock', 'reboot', 'ring', 'message', 'wipe',
        'reset_password', 'install_app', 'uninstall_app', 'clear_app_data', 'push_file',
        'remote_session'
    ));

ALTER TABLE command DROP CONSTRAINT IF EXISTS command_payload_shape_check;
ALTER TABLE command ADD CONSTRAINT command_payload_shape_check CHECK (COALESCE(
    CASE command_type
        WHEN 'message'::text THEN ((jsonb_typeof((payload -> 'text'::text)) = 'string'::text) AND (length(btrim((payload ->> 'text'::text))) > 0) AND (char_length((payload ->> 'text'::text)) <= 500) AND ((payload - 'text'::text) = '{}'::jsonb))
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

CREATE TABLE public.remote_session (
    id                  uuid PRIMARY KEY,
    tenant_id           uuid NOT NULL,
    device_id           uuid NOT NULL,
    command_id          uuid REFERENCES public.command (id) ON DELETE SET NULL,
    started_by_admin_id uuid,
    started_by_email    text NOT NULL,
    status              text NOT NULL CHECK (status IN ('pending', 'active', 'ended')),
    codec               text NOT NULL DEFAULT '',
    end_reason          text NOT NULL DEFAULT '',
    created_at          timestamp with time zone NOT NULL DEFAULT now(),
    connected_at        timestamp with time zone,
    ended_at            timestamp with time zone,
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device (tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX remote_session_device_time_idx ON public.remote_session (tenant_id, device_id, created_at DESC);

ALTER TABLE public.remote_session ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.remote_session FORCE ROW LEVEL SECURITY;
CREATE POLICY remote_session_tenant ON public.remote_session
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app') THEN
        GRANT SELECT, INSERT, UPDATE ON public.remote_session TO cendoryx_app;
    END IF;
END $$;
