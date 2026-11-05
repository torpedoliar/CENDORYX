-- File push (ADR 0015 family, roadmap T9): the admin uploads a file, then dispatches
-- push_file naming it; the agent downloads through its own credential, verifies the
-- SHA-256 and stores it inside the app's own storage. The command payload carries exactly
-- {name, sha256, size_bytes, url} — same discipline as install_app.
ALTER TABLE command DROP CONSTRAINT IF EXISTS command_type_check;
ALTER TABLE command ADD CONSTRAINT command_type_check
    CHECK (command_type IN ('lock', 'reboot', 'message', 'wipe', 'install_app', 'uninstall_app', 'push_file'));

ALTER TABLE command DROP CONSTRAINT IF EXISTS command_payload_shape_check;
ALTER TABLE command ADD CONSTRAINT command_payload_shape_check CHECK (COALESCE(
    CASE command_type
        WHEN 'message'::text THEN ((jsonb_typeof((payload -> 'text'::text)) = 'string'::text) AND (length(btrim((payload ->> 'text'::text))) > 0) AND (char_length((payload ->> 'text'::text)) <= 500) AND ((payload - 'text'::text) = '{}'::jsonb))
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
