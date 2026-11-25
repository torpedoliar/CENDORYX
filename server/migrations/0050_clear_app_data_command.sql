-- Remote clear_app_data clears another application's user data via DevicePolicyManager,
-- excluding the Cendoryx agent itself so enrollment credentials cannot be wiped remotely.
ALTER TABLE command DROP CONSTRAINT IF EXISTS command_type_check;
ALTER TABLE command ADD CONSTRAINT command_type_check
    CHECK (command_type IN (
        'lock', 'reboot', 'ring', 'message', 'wipe',
        'reset_password', 'install_app', 'uninstall_app', 'clear_app_data', 'push_file'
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
        ELSE (payload = '{}'::jsonb)
    END, false));
