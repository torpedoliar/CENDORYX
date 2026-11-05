-- Release channels (ADR 0015, roadmap Fase 2): Pilot receives risky builds first, Stable
-- is what the fleet installs. Existing releases are stable by definition. install_app may
-- name a release id explicitly or resolve the newest release of a package+channel.
ALTER TABLE apk_release ADD COLUMN channel text NOT NULL DEFAULT 'stable' CHECK (channel IN ('pilot', 'stable'));
CREATE INDEX apk_release_channel_idx ON apk_release (tenant_id, package, channel, version_code DESC);

-- P0 fix: install_app was shipped (ADR 0028-era, Turn 21) without widening the command
-- constraints, so NO install_app command could ever reach the database — the type check
-- only knew lock/reboot/message/wipe and the payload shape check had no install_app
-- branch. Both widen here, together with the new uninstall_app (ADR 0015 silent uninstall).
ALTER TABLE command DROP CONSTRAINT IF EXISTS command_type_check;
ALTER TABLE command ADD CONSTRAINT command_type_check
    CHECK (command_type IN ('lock', 'reboot', 'message', 'wipe', 'install_app', 'uninstall_app'));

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
        ELSE (payload = '{}'::jsonb)
    END, false));
